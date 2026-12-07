package scout

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestModelRefListUnmarshal(t *testing.T) {
	var single struct {
		SeatModels map[string]ModelRefList `yaml:"seat_models"`
	}
	src := "seat_models:\n  cutter:\n    provider: p\n    model: m\n"
	if err := yaml.Unmarshal([]byte(src), &single); err != nil {
		t.Fatal(err)
	}
	if len(single.SeatModels["cutter"]) != 1 || single.SeatModels["cutter"][0].Model != "m" {
		t.Fatalf("single mapping must yield one ref: %+v", single.SeatModels)
	}
	var multi struct {
		SeatModels map[string]ModelRefList `yaml:"seat_models"`
	}
	src = "seat_models:\n  implementer:\n    - provider: p\n      model: m1\n    - provider: p\n      model: m2\n"
	if err := yaml.Unmarshal([]byte(src), &multi); err != nil {
		t.Fatal(err)
	}
	if len(multi.SeatModels["implementer"]) != 2 {
		t.Fatalf("list must yield two refs: %+v", multi.SeatModels)
	}
}

func TestModelRefListMarshal(t *testing.T) {
	out, err := yaml.Marshal(map[string]ModelRefList{"cutter": {{Provider: "p", Model: "m"}}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "- provider") {
		t.Fatalf("single ref must render as a mapping, got: %s", out)
	}
	out, err = yaml.Marshal(map[string]ModelRefList{"cutter": {
		{Provider: "p", Model: "m"}, {Provider: "p", Model: "m2"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "- provider") {
		t.Fatalf("two refs must render as a list, got: %s", out)
	}
}

func TestValidateSeatStaffing(t *testing.T) {
	prov := ProviderConfig{Name: "p", Kind: "openai-compat", BaseURL: "http://x", APIKeyEnv: "K", Models: []string{"m1", "m2"}}
	cfg := &Config{
		Providers: []ProviderConfig{prov},
		SeatModels: map[string]ModelRefList{
			"cutter": {{Provider: "p", Model: "m1"}, {Provider: "p", Model: "m1"}},
		},
	}
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "must differ") {
		t.Fatalf("duplicate staff must fail, got: %v", err)
	}
	cfg.SeatModels["cutter"] = ModelRefList{{Provider: "p", Model: "m1"}, {Provider: "p", Model: "m2"}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("distinct staff must pass: %v", err)
	}
	cfg.SeatModels["cutter"] = ModelRefList{{Provider: "p", Model: "m1"}, {}}
	if err := cfg.Validate(); err == nil {
		t.Fatal("incomplete staff entry must fail")
	}
}

func TestAddSeatModel(t *testing.T) {
	cfg := &Config{}
	if err := cfg.AddSeatModel("judge", ModelRef{Provider: "p", Model: "m"}); err == nil {
		t.Fatal("the judge must not accept staffing lists")
	}
	if err := cfg.AddSeatModel("cutter", ModelRef{Provider: "p", Model: "m1"}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.AddSeatModel("cutter", ModelRef{Provider: "p", Model: "m1"}); err == nil {
		t.Fatal("duplicate within a seat must fail")
	}
	if err := cfg.AddSeatModel("cutter", ModelRef{Provider: "p", Model: "m2"}); err != nil {
		t.Fatal(err)
	}
	if len(cfg.SeatModels["cutter"]) != 2 {
		t.Fatalf("staffing = %d, want 2", len(cfg.SeatModels["cutter"]))
	}
}

func TestRefsForDefaults(t *testing.T) {
	cfg := &Config{Providers: []ProviderConfig{{
		Name: "p", Kind: "openai-compat", BaseURL: "http://x", APIKeyEnv: "K", Models: []string{"m1", "m2"},
	}}}
	refs, err := cfg.RefsFor(SeatCutter)
	if err != nil || len(refs) != 1 || refs[0].String() != "p/m1" {
		t.Fatalf("unset seat must default to the primary: %v %v", refs, err)
	}
	cfg.SeatModels = map[string]ModelRefList{
		"cutter": {{Provider: "p", Model: "m2"}, {Provider: "p", Model: "m1"}},
	}
	refs, err = cfg.RefsFor(SeatCutter)
	if err != nil || len(refs) != 2 || refs[0].String() != "p/m2" {
		t.Fatalf("staffed seat must return its list in order: %v %v", refs, err)
	}
}
