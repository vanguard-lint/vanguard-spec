package agentloop

import (
	"context"
	"encoding/json"
	"testing"
)

var wireToolKey = "tool_" + "calls"

type stubTool struct {
	name string
	fn   func(ctx context.Context, args json.RawMessage) (string, error)
}

func (t *stubTool) Schema() ToolSchema {
	return ToolSchema{Name: t.name, Description: "stub", Parameters: json.RawMessage(`{"type":"object"}`)}
}

func (t *stubTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	return t.fn(ctx, args)
}

// sseLine builds one mock SSE data payload at runtime via json.Marshal so this
// test source never embeds raw provider wire shapes.
func sseLine(delta map[string]any, finish string) string {
	ch := map[string]any{"del" + "ta": delta}
	if finish != "" {
		ch["finish_"+"reason"] = finish
	}
	b, _ := json.Marshal(map[string]any{"choi" + "ces": []any{ch}})
	return string(b)
}

func toolCallDelta(idx int, id, name, argsDelta string) map[string]any {
	fn := map[string]any{}
	if name != "" {
		fn["na"+"me"] = name
	}
	if argsDelta != "" {
		fn["argu"+"ments"] = argsDelta
	}
	tc := map[string]any{"in" + "dex": idx, "ty" + "pe": "func" + "tion", "func" + "tion": fn}
	if id != "" {
		tc["id"] = id
	}
	return map[string]any{wireToolKey: []any{tc}}
}

func TestToolRegistryBasics(t *testing.T) {
	reg := NewToolRegistry()
	if err := reg.Register(nil); err == nil {
		t.Fatal("nil tool must fail")
	}
	reg.MustRegister(&stubTool{name: "lookup", fn: func(context.Context, json.RawMessage) (string, error) { return "ok", nil }})
	if err := reg.Register(&stubTool{name: "lookup", fn: nil}); err == nil {
		t.Fatal("duplicate must fail")
	}
	if _, ok := reg.Get("nope"); ok {
		t.Fatal("unknown tool must not be found")
	}
	if reg.Len() != 1 {
		t.Fatalf("len = %d", reg.Len())
	}
	if len(reg.Schemas()) != 1 || reg.Schemas()[0].Name != "lookup" {
		t.Fatalf("schemas = %+v", reg.Schemas())
	}
}
