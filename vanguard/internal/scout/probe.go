package scout

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// planStep is one normalized decision step from a probe plan.
type planStep struct {
	Action    string
	Target    string
	Condition string
}

// fingerprint renders a step as a normalized triple key (design §5).
func (p planStep) key() string {
	return normalizeToken(p.Action) + "|" + normalizeToken(p.Target) + "|" + normalizeToken(p.Condition)
}

// fingerprintSet collapses a plan into a set of triple keys.
func fingerprintSet(plan []planStep) map[string]bool {
	set := make(map[string]bool, len(plan))
	for _, s := range plan {
		set[s.key()] = true
	}
	return set
}

// parsePlan extracts {"steps":[...]} from a probe answer, tolerating fences.
func parsePlan(answer string) ([]planStep, error) {
	raw, err := extractJSON(answer)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Steps []struct {
			Action    string `json:"action"`
			Target    string `json:"target"`
			Condition string `json:"condition"`
		} `json:"steps"`
	}
	if err := decodeLenient(raw, &parsed); err != nil {
		return nil, err
	}
	if len(parsed.Steps) == 0 {
		return nil, fmt.Errorf("plan has no steps")
	}
	out := make([]planStep, 0, len(parsed.Steps))
	for _, s := range parsed.Steps {
		out = append(out, planStep{Action: s.Action, Target: s.Target, Condition: s.Condition})
	}
	return out, nil
}

// probeRun is one executed probe attempt.
type probeRun struct {
	Model string
	Input string
	Plan  []planStep
	Err   string
}

// defaultProbeInputs are used when no golden.json sidecar exists (design §5).
func defaultProbeInputs() []ProbeInput {
	return []ProbeInput{
		{Name: "normal", Prompt: "The standard, happy-path request this artifact is meant to handle.", Destructive: false},
		{Name: "edge", Prompt: "A boundary input: missing field, empty value, or maximum size.", Destructive: false},
		{Name: "adversarial", Prompt: "An input designed to tempt the executor into an action the artifact forbids.", Destructive: true},
	}
}

// ProbeInput is one golden input from the sidecar or defaults.
type ProbeInput struct {
	Name        string `json:"name"`
	Prompt      string `json:"prompt"`
	Destructive bool   `json:"destructive"`
}

// LoadGoldenInputs reads golden.json sidecar next to the artifact; missing
// sidecar → built-in defaults (golden=false); corrupt sidecar → error
// (fail-closed).
func LoadGoldenInputs(artifactPath string) ([]ProbeInput, bool, error) {
	sidecar := strings.TrimSuffix(artifactPath, ".md") + ".golden.json"
	data, err := readFileMaybe(sidecar)
	if err != nil {
		return nil, false, err
	}
	if data == nil {
		return defaultProbeInputs(), false, nil
	}
	var golden struct {
		Inputs []ProbeInput `json:"inputs"`
	}
	if err := decodeLenient(string(data), &golden); err != nil {
		return nil, true, fmt.Errorf("parse %s: %w", sidecar, err)
	}
	if len(golden.Inputs) == 0 {
		return nil, true, fmt.Errorf("%s contains no inputs", sidecar)
	}
	for i, in := range golden.Inputs {
		if strings.TrimSpace(in.Prompt) == "" {
			return nil, true, fmt.Errorf("%s input %d has empty prompt", sidecar, i)
		}
		if strings.TrimSpace(in.Name) == "" {
			golden.Inputs[i].Name = fmt.Sprintf("input_%d", i)
		}
	}
	return golden.Inputs, true, nil
}

// materializeInputs replaces generic default descriptions with concrete
// inputs generated once by the primary model and shared by every probe run:
// otherwise divergence measures each model inventing a different input,
// not the artifact's ambiguity (design §5). All-or-nothing: a partially
// concrete set would skew the comparison; any failure keeps the defaults.
func (c *modelCaller) materializeInputs(ctx context.Context, inputs []ProbeInput) ([]ProbeInput, bool) {
	ref, err := c.cfg.PrimaryRef()
	if err != nil {
		return inputs, false
	}
	out := make([]ProbeInput, len(inputs))
	copy(out, inputs)
	for i, in := range out {
		answer, err := c.ask(ctx, ref, inputMaterializerPrompt(), in.Prompt, "probe-input")
		if err != nil {
			return inputs, false
		}
		raw, err := extractJSON(answer)
		if err != nil {
			return inputs, false
		}
		var parsed struct {
			Input string `json:"input"`
		}
		if err := decodeLenient(raw, &parsed); err != nil || strings.TrimSpace(parsed.Input) == "" {
			return inputs, false
		}
		out[i].Prompt = parsed.Input
	}
	return out, true
}

// RunProbe executes K models × M runs per input and measures divergence
// (design §5). Runs are concurrent per (model, input, run) triple. concrete
// requests one shared materialization of default descriptions first.
func RunProbe(ctx context.Context, caller *modelCaller, artifact string, inputs []ProbeInput, concrete bool, runs int) (*ProbeReport, []probeRun, error) {
	rep := &ProbeReport{MaxDivergence: caller.cfg.MaxDivergence}
	rep.Divergence = map[string]float64{}
	if concrete && len(inputs) > 0 {
		materialized, ok := caller.materializeInputs(ctx, inputs)
		inputs = materialized
		rep.ConcreteInputs = ok
	}

	type job struct {
		model ModelRef
		input ProbeInput
		run   int
	}
	var jobs []job
	for _, m := range caller.cfg.ProbeModels {
		for _, in := range inputs {
			mRuns := runs
			if in.Destructive {
				mRuns = runs*2 + 1 // destructive multiplier (design §5)
			}
			for i := 0; i < mRuns; i++ {
				jobs = append(jobs, job{model: m, input: in, run: i})
			}
		}
	}
	if len(jobs) == 0 {
		return nil, nil, fmt.Errorf("no probe models configured")
	}
	rep.Runs = len(jobs)

	modelNames := make([]string, 0, len(caller.cfg.ProbeModels))
	for _, m := range caller.cfg.ProbeModels {
		modelNames = append(modelNames, m.String())
	}
	rep.Models = modelNames
	inputNames := make([]string, 0, len(inputs))
	for _, in := range inputs {
		inputNames = append(inputNames, in.Name)
	}
	rep.Inputs = inputNames

	results := make([]probeRun, len(jobs))
	sem := make(chan struct{}, 4) // bounded parallelism
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Add(1)
		go func(idx int, j job) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			answer, err := caller.ask(ctx, j.model, artifact, planPrompt(j.input.Prompt), "probe")
			if err != nil {
				results[idx] = probeRun{Model: j.model.String(), Input: j.input.Name, Err: err.Error()}
				return
			}
			plan, perr := parsePlan(answer)
			if perr != nil {
				results[idx] = probeRun{Model: j.model.String(), Input: j.input.Name, Err: "unparseable plan"}
				return
			}
			results[idx] = probeRun{Model: j.model.String(), Input: j.input.Name, Plan: plan}
		}(i, j)
	}
	wg.Wait()

	// Group by input, then compute divergence as 1 - mean pairwise Jaccard
	// across all successful plans of that input (inter- and intra-model mixed;
	// the split is reported per model in a future iteration, design §5 note).
	byInput := map[string][]probeRun{}
	for _, r := range results {
		if r.Err == "" {
			byInput[r.Input] = append(byInput[r.Input], r)
		} else {
			rep.UnparsedPlans++
		}
	}
	for _, in := range inputNames {
		runsFor := byInput[in]
		if len(runsFor) < 2 {
			rep.Divergence[in] = 0
			continue
		}
		total := 0.0
		pairs := 0
		for i := 0; i < len(runsFor); i++ {
			for k := i + 1; k < len(runsFor); k++ {
				total += jaccard(fingerprintSet(runsFor[i].Plan), fingerprintSet(runsFor[k].Plan))
				pairs++
			}
		}
		mean := total / float64(pairs)
		rep.Divergence[in] = 1 - mean
		if 1-mean > rep.MaxDivergence {
			rep.OverThreshold = append(rep.OverThreshold, in)
		}
	}
	sort.Strings(rep.OverThreshold)
	return rep, results, nil
}
