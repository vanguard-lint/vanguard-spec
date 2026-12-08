package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/vanguard-lint/vanguard/internal/scout"
)

// A failed report save must not mask the review verdict: the contract exit
// code wins and the save failure rides rep.Errors (bug sweep: WriteFile
// returned first, so every failed save exited 4 and CI lost the MAJOR 3).
func TestScoutExitDecisionSaveErrorDoesNotMaskVerdict(t *testing.T) {
	saveErr := errors.New("permission denied")

	major := &scout.RunReport{OpenMajor: 1}
	code, err := scoutExitDecision(major, saveErr)
	if code != 3 || err != nil {
		t.Fatalf("MAJOR + failed save must exit 3 with no error, got code=%d err=%v", code, err)
	}
	if len(major.Errors) != 1 || !strings.Contains(major.Errors[0], "saving the report failed") {
		t.Fatalf("save failure must be recorded in the report errors, got %v", major.Errors)
	}

	exec := &scout.RunReport{ExecutionFailed: true}
	code, err = scoutExitDecision(exec, saveErr)
	if code != 4 || err != nil {
		t.Fatalf("execution failure + failed save must exit 4, got code=%d err=%v", code, err)
	}
	if len(exec.Errors) != 1 {
		t.Fatalf("execution failure must also record the save failure, got %v", exec.Errors)
	}
}

// A clean review keeps the pre-existing behavior: the failed save IS the
// run's error (the caller exits 4).
func TestScoutExitDecisionCleanReviewPropagatesSaveError(t *testing.T) {
	saveErr := fmt.Errorf("disk full")
	code, err := scoutExitDecision(&scout.RunReport{}, saveErr)
	if code != 0 {
		t.Fatalf("clean review must not exit non-zero from the decision itself, got %d", code)
	}
	if !errors.Is(err, saveErr) {
		t.Fatalf("clean review must propagate the save error, got %v", err)
	}
	code, err = scoutExitDecision(&scout.RunReport{}, nil)
	if code != 0 || err != nil {
		t.Fatalf("clean review with a good save must stay 0/nil, got %d %v", code, err)
	}
}

func TestParseModelRefHandlesSlashedModelIds(t *testing.T) {
	cfg := &scout.Config{
		Providers: []scout.ProviderConfig{
			{Name: "9router", Models: []string{
				"netmind/zai-org/GLM-5.3-Flash",
				"netmind/MiniMax/MiniMax-M3",
			}},
		},
	}
	ref, err := parseModelRef(cfg, "9router/netmind/MiniMax/MiniMax-M3")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ref.Provider != "9router" || ref.Model != "netmind/MiniMax/MiniMax-M3" {
		t.Fatalf("wrong split: %s", ref.String())
	}
}

func TestParseModelRefRejectsBadRefs(t *testing.T) {
	cfg := &scout.Config{Providers: []scout.ProviderConfig{{Name: "9router"}}}
	if _, err := parseModelRef(cfg, "just-a-name"); err == nil {
		t.Fatal("ref without a slash must be rejected")
	}
	ref, err := parseModelRef(cfg, "unknown/model-x")
	if err != nil {
		t.Fatalf("unconfigured provider must fall through to the plain split: %v", err)
	}
	if ref.Provider != "unknown" || ref.Model != "model-x" {
		t.Fatalf("fallback split wrong: %s", ref.String())
	}
}
