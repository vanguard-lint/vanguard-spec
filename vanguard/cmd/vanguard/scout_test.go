package main

import (
	"testing"

	"github.com/vanguard-lint/vanguard/internal/scout"
)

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
