package scout

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestConfigRoundtrip(t *testing.T) {
	withUserConfigPath(t, t.TempDir())
	cfg := &Config{
		Providers: []ProviderConfig{{
			Name: "p", Kind: "openai-compat", BaseURL: "https://example.test/v1",
			APIKeyEnv: "P_KEY", Models: []string{"m1"},
		}},
	}
	if err := cfg.SaveUser(); err != nil {
		t.Fatalf("save user: %v", err)
	}
	loaded, err := LoadUser()
	if err != nil {
		t.Fatalf("load user: %v", err)
	}
	if len(loaded.Providers) != 1 || loaded.Providers[0].Name != "p" || loaded.Providers[0].APIKeyEnv != "P_KEY" {
		t.Fatalf("roundtrip mismatch: %+v", loaded.Providers)
	}
}

// withUserConfigPath redirects the user wiring file into dir for the test.
func withUserConfigPath(t *testing.T, dir string) {
	t.Helper()
	old := userConfigPath
	userConfigPath = func() (string, error) { return filepath.Join(dir, ConfigFileName), nil }
	t.Cleanup(func() { userConfigPath = old })
}

func TestLoadConfigMergesUserWiringWithStorePolicy(t *testing.T) {
	userDir := t.TempDir()
	withUserConfigPath(t, userDir)
	user := &Config{
		Providers: []ProviderConfig{{
			Name: "p", Kind: "openai-compat", BaseURL: "https://example.test/v1",
			APIKeyEnv: "P_KEY", Models: []string{"m1"},
		}},
		SeatModels: map[string]ModelRefList{"judge": {{Provider: "p", Model: "m1"}}},
	}
	if err := user.SaveUser(); err != nil {
		t.Fatalf("save user: %v", err)
	}
	store := t.TempDir()
	policy := &Config{Language: "vi"}
	if err := policy.SavePolicy(store); err != nil {
		t.Fatalf("save policy: %v", err)
	}
	merged, err := LoadConfig(store)
	if err != nil {
		t.Fatalf("load merged: %v", err)
	}
	if len(merged.Providers) != 1 || merged.Providers[0].Name != "p" {
		t.Fatalf("wiring lost: %+v", merged.Providers)
	}
	if merged.Language != "vi" {
		t.Fatalf("policy not overlaid: %+v", merged)
	}
	if _, ok := merged.SeatModels["judge"]; !ok {
		t.Fatalf("seat wiring lost: %+v", merged.SeatModels)
	}
}

func TestLoadConfigRejectsWiringInStore(t *testing.T) {
	withUserConfigPath(t, t.TempDir())
	store := t.TempDir()
	// Write the store file directly: SavePolicy strips wiring, and this test
	// asserts the guard against a hand-written or stale wired store file.
	if err := os.WriteFile(filepath.Join(store, ConfigFileName), []byte("providers:\n  - name: p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadConfig(store)
	if err == nil {
		t.Fatal("store config with wiring must fail loud")
	}
	if !strings.Contains(err.Error(), "migrate") {
		t.Fatalf("error must hint at migrate, got: %v", err)
	}
}

func TestMigrateWiringMovesWiringToUserConfig(t *testing.T) {
	userDir := t.TempDir()
	withUserConfigPath(t, userDir)
	store := t.TempDir()
	storeYaml := "language: en\nproviders:\n  - name: p\n    kind: openai-compat\n    base_url: https://example.test/v1\n    api_key_env: P_KEY\n    models:\n      - m1\nseat_models:\n  judge:\n    provider: p\n    model: m1\n"
	if err := os.WriteFile(filepath.Join(store, ConfigFileName), []byte(storeYaml), 0o644); err != nil {
		t.Fatal(err)
	}
	summary, err := MigrateWiring(store)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if summary == "" {
		t.Fatal("empty summary")
	}
	// Merged view keeps the wiring and the policy.
	merged, err := LoadConfig(store)
	if err != nil {
		t.Fatalf("load after migrate: %v", err)
	}
	if len(merged.Providers) != 1 || merged.Language != "en" {
		t.Fatalf("merged view broken: %+v", merged)
	}
	// The store file no longer carries wiring (parse, don't grep).
	data, err := os.ReadFile(filepath.Join(store, ConfigFileName))
	if err != nil {
		t.Fatal(err)
	}
	var storeCfg Config
	if err := yaml.Unmarshal(data, &storeCfg); err != nil {
		t.Fatal(err)
	}
	if storeCfg.hasWiring() {
		t.Fatalf("store still carries wiring: %s", data)
	}
	// Migrating twice is a no-op the second time.
	summary2, err := MigrateWiring(store)
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if !strings.Contains(summary2, "nothing to migrate") {
		t.Fatalf("second migrate should be a no-op, got: %s", summary2)
	}
}

func TestLoadConfigMissingFileIsEmpty(t *testing.T) {
	withUserConfigPath(t, t.TempDir())
	cfg, err := LoadConfig(t.TempDir())
	if err != nil {
		t.Fatalf("missing config must load empty, got %v", err)
	}
	if len(cfg.Providers) != 0 {
		t.Fatalf("expected empty config, got %+v", cfg)
	}
}

func TestLoadConfigCorruptFails(t *testing.T) {
	withUserConfigPath(t, t.TempDir())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ConfigFileName), []byte("{{{: nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(dir); err == nil {
		t.Fatal("corrupt config must fail loud")
	}
}

func TestConfigValidateFailures(t *testing.T) {
	cases := []func(*Config){
		func(c *Config) { c.Providers[0].Name = "" },
		func(c *Config) { c.Providers[0].Kind = "anthropic" },
		func(c *Config) { c.Providers[0].BaseURL = "" },
		func(c *Config) { c.Providers[0].APIKeyEnv = "" },
		func(c *Config) { c.Providers[0].Models = nil },
		func(c *Config) {
			c.SeatModels = map[string]ModelRefList{"nonexistent_seat": {{Provider: "p", Model: "m1"}}}
		},
	}
	for i, mutate := range cases {
		cfg := scoutTestConfig("https://example.test")
		mutate(cfg)
		if err := cfg.Validate(); err == nil {
			t.Fatalf("case %d must fail validation", i)
		}
	}
	if err := scoutTestConfig("https://example.test").Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

// The comprehension seat runs in every review, so the CLI must be able to
// staff it like any other seat.
func TestSeatModelApiCoversComprehensionSeat(t *testing.T) {
	cfg := scoutTestConfig("https://example.test")
	if err := cfg.SetSeatModel(string(SeatComprehension), ModelRef{Provider: "mock", Model: "m2"}); err != nil {
		t.Fatalf("SetSeatModel comprehension: %v", err)
	}
	if err := cfg.AddSeatModel(string(SeatComprehension), ModelRef{Provider: "mock", Model: "m1"}); err != nil {
		t.Fatalf("AddSeatModel comprehension: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate with a staffed comprehension seat: %v", err)
	}
}

func TestRefForFallback(t *testing.T) {
	cfg := scoutTestConfig("https://example.test")
	ref, err := cfg.RefFor(SeatClarity) // unassigned → primary (first provider model)
	if err != nil {
		t.Fatalf("RefFor: %v", err)
	}
	if ref.String() != "mock/m1" {
		t.Fatalf("fallback ref = %s", ref.String())
	}
	if err := cfg.SetSeatModel(string(SeatClarity), ModelRef{Provider: "mock", Model: "m2"}); err != nil {
		t.Fatalf("SetSeatModel: %v", err)
	}
	if ref, _ := cfg.RefFor(SeatClarity); ref.String() != "mock/m2" {
		t.Fatalf("explicit seat ref = %s", ref.String())
	}
	if err := cfg.SetSeatModel("bogus", ModelRef{Provider: "mock", Model: "m2"}); err == nil {
		t.Fatal("unknown seat must fail")
	}
}

func TestAPIKeyFromEnv(t *testing.T) {
	p := &ProviderConfig{Name: "p", APIKeyEnv: "SCOUT_TEST_KEY"}
	if _, err := p.APIKey(); err == nil {
		t.Fatal("missing env must fail")
	}
	t.Setenv("SCOUT_TEST_KEY", "  secret  ")
	key, err := p.APIKey()
	if err != nil || key != "secret" {
		t.Fatalf("key = %q err = %v", key, err)
	}
}

func TestDefaultsFill(t *testing.T) {
	cfg := &Config{}
	cfg.defaults()
	if cfg.Language != "en" {
		t.Fatalf("defaults = %+v", cfg)
	}
}

// A half-configured judge ref (model named, provider missing) must fail
// validation exactly like a seat ref does — a silent pass would surface
// as a mid-run provider lookup error instead of a config error.
func TestValidateJudgeHalfConfigured(t *testing.T) {
	c := &Config{
		Providers: []ProviderConfig{{Name: "p", BaseURL: "http://x", APIKeyEnv: "K", Models: []string{"m1"}}},
	}
	c.JudgeModel = ModelRef{Model: "m1"}
	if err := c.Validate(); err == nil {
		t.Fatal("judge ref without provider must fail validation")
	}
	c.JudgeModel = ModelRef{Provider: "p", Model: "m1"}
	if err := c.Validate(); err != nil {
		t.Fatalf("complete judge ref must pass: %v", err)
	}
}

// SaveUser must leave an EXISTING user file owner-only: WriteFile's perm
// applies at creation only. Windows cannot represent POSIX perms, so the
// assertion is Unix-only; the chmod call itself is best-effort there.
func TestSaveUserChmodExistingFile(t *testing.T) {
	dir := t.TempDir()
	withUserConfigPath(t, dir)
	if err := os.WriteFile(filepath.Join(dir, ConfigFileName), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &Config{Providers: []ProviderConfig{{Name: "p", BaseURL: "http://x", APIKeyEnv: "K", Models: []string{"m1"}}}}
	if err := c.SaveUser(); err != nil {
		t.Fatalf("save: %v", err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	fi, err := os.Stat(filepath.Join(dir, ConfigFileName))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("existing user config must be owner-only, got %s", fi.Mode())
	}
}
