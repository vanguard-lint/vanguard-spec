package agentloop

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// helper: a two-event session appended through the real Session API so the
// events satisfy every structural validation, then persisted.
func seedStore(t *testing.T, id string) (*MemorySessionStore, []SessionEvent) {
	t.Helper()
	store := NewMemorySessionStore()
	sess, err := NewSession(SessionHeader{Version: 4, ID: id, CreatedAtMs: 1000}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Append(EventTurnStart, nil, nil, TurnStartData{Turn: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Append(EventUserMessage, AppendSurfaceOp(), nil,
		SurfaceMessageData{Message: TextMessage(RoleUser, "q")}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEvents(context.Background(), sess.Header(), sess.Events()); err != nil {
		t.Fatal(err)
	}
	return store, sess.Events()
}

// Contract (deepseek-harness assertContiguous, ported per bug sweep F15):
// a batch that does not continue the stored log contiguously is rejected as
// a whole — no partial store, no silent drop.
func TestSaveEventsRejectsSeqGap(t *testing.T) {
	store, _ := seedStore(t, "s1")
	newEv := SessionEvent{Seq: 5, Type: EventAssistantMessage,
		Data: mustJSON(t, SurfaceMessageData{Message: TextMessage(RoleAssistant, "a")})}
	err := store.SaveEvents(context.Background(), SessionHeader{Version: 4, ID: "s1"}, []SessionEvent{newEv})
	if err == nil || !strings.Contains(err.Error(), "seq mismatch") {
		t.Fatalf("seq gap must fail loud, got: %v", err)
	}
	sess, lerr := store.Load(context.Background(), "s1")
	if lerr != nil {
		t.Fatal(lerr)
	}
	if sess == nil || sess.Len() != 2 {
		t.Fatalf("rejected batch must leave the stored log untouched, got %v", sess)
	}
}

// A re-append of an already-stored seq is rejected, not duplicated.
func TestSaveEventsRejectsDuplicateSeq(t *testing.T) {
	store, evs := seedStore(t, "s2")
	err := store.SaveEvents(context.Background(), SessionHeader{Version: 4, ID: "s2"}, evs[:1])
	if err == nil || !strings.Contains(err.Error(), "seq mismatch") {
		t.Fatalf("re-append of a stored seq must fail loud, got: %v", err)
	}
}

// A mid-batch gap rejects the whole batch atomically.
func TestSaveEventsRejectsMidBatchGap(t *testing.T) {
	store, _ := seedStore(t, "s3")
	batch := []SessionEvent{
		{Seq: 2, Type: EventAssistantMessage, Data: mustJSON(t, SurfaceMessageData{Message: TextMessage(RoleAssistant, "a")})},
		{Seq: 4, Type: EventAssistantMessage, Data: mustJSON(t, SurfaceMessageData{Message: TextMessage(RoleAssistant, "b")})},
	}
	err := store.SaveEvents(context.Background(), SessionHeader{Version: 4, ID: "s3"}, batch)
	if err == nil || !strings.Contains(err.Error(), "expected 3") {
		t.Fatalf("mid-batch gap must name the expected seq, got: %v", err)
	}
	sess, lerr := store.Load(context.Background(), "s3")
	if lerr != nil {
		t.Fatal(lerr)
	}
	if sess.Len() != 2 {
		t.Fatalf("neither event of the rejected batch may be stored, got %d", sess.Len())
	}
}

// An empty batch must never materialize a header-only shell: the session
// does not exist until its first events land (DSH lazy materialization).
func TestSaveEventsEmptyBatchCreatesNoShell(t *testing.T) {
	store := NewMemorySessionStore()
	err := store.SaveEvents(context.Background(), SessionHeader{Version: 4, ID: "shell"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sess, lerr := store.Load(context.Background(), "shell")
	if lerr != nil {
		t.Fatal(lerr)
	}
	if sess != nil {
		t.Fatalf("empty batch must not create a session shell, got %d events", sess.Len())
	}
}

// Happy path: the first save materializes header + events; the next save
// continues the chain.
func TestSaveEventsContiguousAppends(t *testing.T) {
	store, evs := seedStore(t, "s4")
	next, err := NewSession(SessionHeader{Version: 4, ID: "s4", CreatedAtMs: 1000}, evs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := next.Append(EventAssistantMessage, AppendSurfaceOp(), nil,
		SurfaceMessageData{Message: TextMessage(RoleAssistant, "a")}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEvents(context.Background(), next.Header(), next.EventsFrom(len(evs))); err != nil {
		t.Fatal(err)
	}
	sess, lerr := store.Load(context.Background(), "s4")
	if lerr != nil {
		t.Fatal(lerr)
	}
	if sess.Len() != 3 {
		t.Fatalf("contiguous append must land, got %d events", sess.Len())
	}
}
