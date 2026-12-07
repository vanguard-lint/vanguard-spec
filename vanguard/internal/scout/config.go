package scout

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// ConfigFileName is the store-scoped scout configuration file.
const ConfigFileName = "scout.yaml"

// ProviderConfig declares one LLM endpoint in the style of a provider
// registry: the API key is never stored, only the env var name that holds it.
type ProviderConfig struct {
	Name      string   `yaml:"name"`
	Kind      string   `yaml:"kind"` // "openai-compat" (v1)
	BaseURL   string   `yaml:"base_url"`
	APIKeyEnv string   `yaml:"api_key_env"`
	Models    []string `yaml:"models"`
}

// ModelRef points at provider/model.
type ModelRef struct {
	Provider string `yaml:"provider"`
	Model    string `yaml:"model"`
}

// String renders "provider/model".
func (m ModelRef) String() string { return m.Provider + "/" + m.Model }

// SeatName is one council role; seats and their defaults live here.
type SeatName string

const (
	SeatImplementer  SeatName = "implementer"
	SeatCutter       SeatName = "cutter"
	SeatClarity      SeatName = "clarity"
	SeatConsistency  SeatName = "consistency"
	SeatCompleteness SeatName = "completeness"
	SeatLoophole     SeatName = "loophole"
	SeatEconomy      SeatName = "economy"
	SeatJudge        SeatName = "judge"
)

// Tier1Seats / Tier2Seats are the seat rosters per tier (design §6).
var Tier1Seats = []SeatName{SeatImplementer, SeatCutter}
var Tier2Seats = []SeatName{SeatClarity, SeatConsistency, SeatCompleteness, SeatLoophole, SeatEconomy}

// Config is .vanguard/scout.yaml. Prompt/schema fields are always English;
// `Language` only controls the prose language of rationales and reports.
type Config struct {
	Language      string              `yaml:"language"`       // prose language, default "en"
	WorkspaceRoot string              `yaml:"workspace_root"` // default: repo root containing .vanguard
	Providers     []ProviderConfig    `yaml:"providers"`
	ProbeModels   []ModelRef          `yaml:"probe_models"` // K models for probes (default: first provider model)
	SeatModels    map[string]ModelRef `yaml:"seat_models"`  // seat name -> model (default: first provider model)
	JudgeModel    ModelRef            `yaml:"judge_model"`
	ProbeRuns     int                 `yaml:"probe_runs"`     // M per input, default 2
	MaxDivergence float64             `yaml:"max_divergence"` // default 0.34
	BudgetLines   map[string]int      `yaml:"budget_lines"`   // kind -> max lines
}

// UserConfigDir returns the user-level scout config directory (~/.vanguard).
// LLM wiring (providers, base URLs, key env names, model assignments) lives
// here — mirroring OCR's split of wiring (user home) from review policy (repo).
func UserConfigDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home: %w", err)
	}
	return filepath.Join(home, ".vanguard"), nil
}

// userConfigPath is a package var so tests can redirect the user file.
var userConfigPath = func() (string, error) {
	dir, err := UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ConfigFileName), nil
}

// LoadUser reads the user wiring file (~/.vanguard/scout.yaml); a missing
// file is an empty config (provider setup then populates it). A corrupt
// file fails loud.
func LoadUser() (*Config, error) {
	path, err := userConfigPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return &Config{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return &cfg, nil
}

// userYAML renders the wiring file cleanly: empty fields are omitted so the
// user file carries only what is set.
type userYAML struct {
	Language      string              `yaml:"language,omitempty"`
	WorkspaceRoot string              `yaml:"workspace_root,omitempty"`
	Providers     []ProviderConfig    `yaml:"providers,omitempty"`
	ProbeModels   []ModelRef          `yaml:"probe_models,omitempty"`
	SeatModels    map[string]ModelRef `yaml:"seat_models,omitempty"`
	JudgeModel    *ModelRef           `yaml:"judge_model,omitempty"`
}

// SaveUser writes the wiring fields (providers, model assignments, language,
// workspace root) to the user file with owner-only permissions.
func (c *Config) SaveUser() error {
	path, err := userConfigPath()
	if err != nil {
		return err
	}
	out := userYAML{
		Language:      c.Language,
		WorkspaceRoot: c.WorkspaceRoot,
		Providers:     c.Providers,
		ProbeModels:   c.ProbeModels,
		SeatModels:    c.SeatModels,
	}
	if c.JudgeModel.Provider != "" || c.JudgeModel.Model != "" {
		judge := c.JudgeModel
		out.JudgeModel = &judge
	}
	data, err := yaml.Marshal(out)
	if err != nil {
		return fmt.Errorf("marshal scout user config: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// policyYAML renders the store's policy file: wiring-shaped fields never
// appear, even as empty keys.
type policyYAML struct {
	Language      string         `yaml:"language,omitempty"`
	ProbeRuns     int            `yaml:"probe_runs,omitempty"`
	MaxDivergence float64        `yaml:"max_divergence,omitempty"`
	BudgetLines   map[string]int `yaml:"budget_lines,omitempty"`
}

// SavePolicy writes the policy fields (probe tuning, divergence, budgets)
// back to the store's scout.yaml. LLM wiring is never written to the store —
// the committed repo must not carry base URLs or key env names.
func (c *Config) SavePolicy(storeDir string) error {
	out := policyYAML{
		Language:      c.Language,
		ProbeRuns:     c.ProbeRuns,
		MaxDivergence: c.MaxDivergence,
		BudgetLines:   c.BudgetLines,
	}
	data, err := yaml.Marshal(out)
	if err != nil {
		return fmt.Errorf("marshal scout policy config: %w", err)
	}
	path := filepath.Join(storeDir, ConfigFileName)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// hasWiring reports whether the config carries LLM wiring fields.
func (c *Config) hasWiring() bool {
	return len(c.Providers) > 0 || len(c.ProbeModels) > 0 || len(c.SeatModels) > 0 ||
		c.JudgeModel.Provider != "" || c.JudgeModel.Model != ""
}

// LoadConfig returns the merged scout config: LLM wiring comes from the user
// file (~/.vanguard/scout.yaml, never committed) and review policy may come
// from the store's scout.yaml (repo wins when set). A store file carrying
// wiring fails loud with a migrate hint.
func LoadConfig(storeDir string) (*Config, error) {
	merged, err := LoadUser()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(storeDir, ConfigFileName)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return merged, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var repo Config
	if err := yaml.Unmarshal(data, &repo); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if repo.hasWiring() {
		return nil, fmt.Errorf(
			"%s carries LLM wiring (providers/probe_models/seat_models/judge_model); provider wiring must live in the user config (~/.vanguard/%s), never in the committed store — run `vanguard scout config migrate`",
			path, ConfigFileName)
	}
	if repo.Language != "" {
		merged.Language = repo.Language
	}
	if repo.ProbeRuns > 0 {
		merged.ProbeRuns = repo.ProbeRuns
	}
	if repo.MaxDivergence > 0 && repo.MaxDivergence < 1 {
		merged.MaxDivergence = repo.MaxDivergence
	}
	if len(repo.BudgetLines) > 0 {
		merged.BudgetLines = repo.BudgetLines
	}
	return merged, nil
}

// MigrateWiring moves LLM wiring from the store config to the user config
// (one-time split for configs written before the OCR-style layout). The store
// file is rewritten with policy only. Returns a human-readable summary.
func MigrateWiring(storeDir string) (string, error) {
	path := filepath.Join(storeDir, ConfigFileName)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "store config not found; nothing to migrate", nil
	}
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	var repo Config
	if err := yaml.Unmarshal(data, &repo); err != nil {
		return "", fmt.Errorf("parse %s: %w", path, err)
	}
	if !repo.hasWiring() {
		return "store config carries no wiring; nothing to migrate", nil
	}
	user, err := LoadUser()
	if err != nil {
		return "", err
	}
	// Store wiring fills gaps in the user config; existing user entries win.
	for _, p := range repo.Providers {
		if _, err := user.Provider(p.Name); err != nil {
			user.Providers = append(user.Providers, p)
		}
	}
	for _, m := range repo.ProbeModels {
		dup := false
		for _, u := range user.ProbeModels {
			if u == m {
				dup = true
				break
			}
		}
		if !dup {
			user.ProbeModels = append(user.ProbeModels, m)
		}
	}
	if user.SeatModels == nil {
		user.SeatModels = map[string]ModelRef{}
	}
	for seat, m := range repo.SeatModels {
		if _, ok := user.SeatModels[seat]; !ok {
			user.SeatModels[seat] = m
		}
	}
	if user.JudgeModel.Provider == "" && user.JudgeModel.Model == "" && repo.JudgeModel.Provider != "" {
		user.JudgeModel = repo.JudgeModel
	}
	if user.Language == "" {
		user.Language = repo.Language
	}
	if user.WorkspaceRoot == "" {
		user.WorkspaceRoot = repo.WorkspaceRoot
	}
	if err := user.SaveUser(); err != nil {
		return "", err
	}
	// The user file now owns wiring; rewrite the store with policy only.
	policy := &Config{
		Language:      repo.Language,
		ProbeRuns:     repo.ProbeRuns,
		MaxDivergence: repo.MaxDivergence,
		BudgetLines:   repo.BudgetLines,
	}
	if err := policy.SavePolicy(storeDir); err != nil {
		return "", err
	}
	return fmt.Sprintf("moved %d provider(s), %d probe model(s), %d seat assignment(s) to %s; store config now holds policy only",
		len(repo.Providers), len(repo.ProbeModels), len(repo.SeatModels), "the user config (~/.vanguard/scout.yaml)"), nil
}

// defaults fills unset fields; called after load, before use.
func (c *Config) defaults() {
	if strings.TrimSpace(c.Language) == "" {
		c.Language = "en"
	}
	if c.ProbeRuns <= 0 {
		c.ProbeRuns = 2
	}
	if c.MaxDivergence <= 0 || c.MaxDivergence >= 1 {
		c.MaxDivergence = 0.34
	}
}

// PrimaryRef returns the first probe model or, failing that, the first
// provider's first model — the default for any unconfigured seat.
func (c *Config) PrimaryRef() (ModelRef, error) {
	if len(c.ProbeModels) > 0 {
		return c.ProbeModels[0], nil
	}
	if len(c.Providers) > 0 && len(c.Providers[0].Models) > 0 {
		return ModelRef{Provider: c.Providers[0].Name, Model: c.Providers[0].Models[0]}, nil
	}
	return ModelRef{}, fmt.Errorf("no models configured: add a provider with `vanguard scout config provider add`")
}

// RefFor returns the model for a seat, falling back to the primary.
func (c *Config) RefFor(seat SeatName) (ModelRef, error) {
	if c.SeatModels != nil {
		if ref, ok := c.SeatModels[string(seat)]; ok && ref.Provider != "" && ref.Model != "" {
			return ref, nil
		}
	}
	return c.PrimaryRef()
}

// JudgeRef returns the judge model: judge_model first, then
// seat_models["judge"], then the primary — one merged source of truth so
// `config model set judge` always takes effect.
func (c *Config) JudgeRef() (ModelRef, error) {
	if c.JudgeModel.Provider != "" && c.JudgeModel.Model != "" {
		return c.JudgeModel, nil
	}
	return c.RefFor(SeatJudge)
}

// ProbeModelStrings renders the probe fleet for display.
func (c *Config) ProbeModelStrings() []string {
	out := make([]string, 0, len(c.ProbeModels))
	for _, m := range c.ProbeModels {
		out = append(out, m.String())
	}
	return out
}

// AddProbeModel appends to the probe fleet, rejecting duplicates.
func (c *Config) AddProbeModel(ref ModelRef) error {
	for _, m := range c.ProbeModels {
		if m == ref {
			return fmt.Errorf("model %s already in the probe fleet", ref.String())
		}
	}
	c.ProbeModels = append(c.ProbeModels, ref)
	return nil
}

// SetSeatModel assigns one seat; unknown seats fail with the roster.
func (c *Config) SetSeatModel(seat string, ref ModelRef) error {
	switch SeatName(seat) {
	case SeatImplementer, SeatCutter, SeatClarity, SeatConsistency,
		SeatCompleteness, SeatLoophole, SeatEconomy, SeatJudge:
	default:
		return fmt.Errorf("unknown seat %q (roster: %s, judge)", seat, strings.Join(seatNames(), ", "))
	}
	if c.SeatModels == nil {
		c.SeatModels = map[string]ModelRef{}
	}
	c.SeatModels[seat] = ref
	return nil
}

// seatNames renders the roster for error messages.
func seatNames() []string {
	return []string{string(SeatImplementer), string(SeatCutter), string(SeatClarity),
		string(SeatConsistency), string(SeatCompleteness), string(SeatLoophole), string(SeatEconomy)}
}

// Provider returns the named provider.
func (c *Config) Provider(name string) (*ProviderConfig, error) {
	for i := range c.Providers {
		if c.Providers[i].Name == name {
			return &c.Providers[i], nil
		}
	}
	return nil, fmt.Errorf("provider %q not configured", name)
}

// APIKey resolves the provider key from the environment at call time.
func (p *ProviderConfig) APIKey() (string, error) {
	if p.APIKeyEnv == "" {
		return "", fmt.Errorf("provider %q has no api_key_env set", p.Name)
	}
	key := os.Getenv(p.APIKeyEnv)
	if strings.TrimSpace(key) == "" {
		return "", fmt.Errorf("environment variable %s for provider %q is empty", p.APIKeyEnv, p.Name)
	}
	return strings.TrimSpace(key), nil
}

// Validate checks structural invariants (fail-closed before any model call).
func (c *Config) Validate() error {
	seen := map[string]bool{}
	for _, p := range c.Providers {
		if p.Name == "" {
			return fmt.Errorf("provider with empty name")
		}
		if seen[p.Name] {
			return fmt.Errorf("duplicate provider %q", p.Name)
		}
		seen[p.Name] = true
		if p.Kind != "" && p.Kind != "openai-compat" {
			return fmt.Errorf("provider %q: unsupported kind %q (only openai-compat)", p.Name, p.Kind)
		}
		if p.BaseURL == "" {
			return fmt.Errorf("provider %q: base_url required", p.Name)
		}
		if p.APIKeyEnv == "" {
			return fmt.Errorf("provider %q: api_key_env required", p.Name)
		}
		if len(p.Models) == 0 {
			return fmt.Errorf("provider %q: at least one model required", p.Name)
		}
	}
	for seat := range c.SeatModels {
		switch SeatName(seat) {
		case Tier1Seats[0], Tier1Seats[1], Tier2Seats[0], Tier2Seats[1], Tier2Seats[2], Tier2Seats[3], Tier2Seats[4], SeatJudge:
		default:
			return fmt.Errorf("seat_models: unknown seat %q", seat)
		}
	}
	// Every configured model reference must point at a known provider/model
	// so config errors surface before any model call (design §12.4).
	if err := c.validateModelRefs(); err != nil {
		return err
	}
	return nil
}

// validateModelRefs checks that probe, seat, and judge model references
// resolve to a configured provider model.
func (c *Config) validateModelRefs() error {
	for _, m := range c.ProbeModels {
		if !c.modelRefValid(m) {
			return fmt.Errorf("probe_models: %s references an unknown provider/model", m.String())
		}
	}
	for seat, m := range c.SeatModels {
		if (m.Provider != "" || m.Model != "") && !c.modelRefValid(m) {
			return fmt.Errorf("seat_models[%s]: %s references an unknown provider/model", seat, m.String())
		}
	}
	if c.JudgeModel.Provider != "" && !c.modelRefValid(c.JudgeModel) {
		return fmt.Errorf("judge_model: %s references an unknown provider/model", c.JudgeModel.String())
	}
	return nil
}

// modelRefValid reports whether ref names a configured provider and one of
// its models.
func (c *Config) modelRefValid(ref ModelRef) bool {
	p, err := c.Provider(ref.Provider)
	if err != nil {
		return false
	}
	for _, m := range p.Models {
		if m == ref.Model {
			return true
		}
	}
	return false
}
