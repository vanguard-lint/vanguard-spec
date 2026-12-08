package agentloop

import (
	"context"
	"log"
	"sync"
	"time"
)

// AgentManager maintains scoped ReactLoopAgent instances per SessionID
// (mirroring AgentLoop factory in DeepSeek Harness so different sessions run concurrently).
type AgentManager struct {
	mu       sync.Mutex
	cfg      AgentConfig
	streamer LLMStreamer
	store    SessionStore
	agents   map[string]*ReactLoopAgent
}

func NewAgentManager(cfg AgentConfig, streamer LLMStreamer, store SessionStore) *AgentManager {
	if store == nil {
		store = NewMemorySessionStore()
	}
	return &AgentManager{
		cfg:      cfg,
		streamer: streamer,
		store:    store,
		agents:   make(map[string]*ReactLoopAgent),
	}
}

func (m *AgentManager) Configured() bool {
	return m != nil && m.streamer != nil && m.streamer.Configured()
}

func (m *AgentManager) Model() string {
	if m == nil {
		return ""
	}
	if m.cfg.Model != "" {
		return m.cfg.Model
	}
	if m.streamer != nil {
		return m.streamer.ModelName()
	}
	return ""
}

// AgentFor returns the dedicated ReactLoopAgent for sessionID.
func (m *AgentManager) AgentFor(sessionID string) *ReactLoopAgent {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ag, ok := m.agents[sessionID]; ok {
		return ag
	}
	ag := NewReactLoopAgent(m.cfg, m.streamer, m.store)
	m.agents[sessionID] = ag
	return ag
}

// ResetSession deletes persisted state and detaches the in-memory agent for sessionID.
func (m *AgentManager) ResetSession(ctx context.Context, sessionID string) error {
	m.mu.Lock()
	var ag *ReactLoopAgent
	if a, ok := m.agents[sessionID]; ok {
		a.Cancel(CancelUser) // locks a.mu internally
		a.mu.Lock()
		a.epoch++ // reject turns queued before this reset (bug sweep F6/F7)
		a.mu.Unlock()
		ag = a
		delete(m.agents, sessionID)
	}
	m.mu.Unlock()
	if ag != nil {
		// The cancelled turn's final persist (Background context) must land
		// BEFORE the store delete, or it re-writes the deleted session.
		// WaitIdle must not ride the request ctx: a caller that already
		// hung up would skip the wait entirely and let the persist race
		// the delete. Wait on a detached bound that outlasts the persist's
		// own 10s budget (agent.go saveCtx), so it lands or fails first.
		deadline, cancelWait := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancelWait()
		ag.WaitIdle(deadline)
	}
	if m.store != nil {
		return m.store.Delete(ctx, sessionID)
	}
	return nil
}

// Ask executes a turn on the session's ReactLoopAgent (optionally resetting prior session state first).
func (m *AgentManager) Ask(ctx context.Context, input TurnInput, resetSession bool) (*TurnResult, error) {
	if m == nil || !m.Configured() {
		return nil, &LlmError{Code: ErrCodeInvalidCredential, Message: "agent loop LLM is not configured"}
	}
	sid := input.SessionID
	if sid == "" {
		sid = "default"
		input.SessionID = sid
	}
	if resetSession {
		if err := m.ResetSession(ctx, sid); err != nil {
			log.Printf("agentloop: reset session %s failed (old conversation may be kept): %v", sid, err)
		}
	}
	ag := m.AgentFor(sid)
	return ag.RunTurn(ctx, input)
}

// LoadTranscript fetches persisted human-visible turns for sessionID (nil slice when none exist).
func (m *AgentManager) LoadTranscript(ctx context.Context, sessionID string) ([]TranscriptTurn, error) {
	if m == nil || m.store == nil || sessionID == "" {
		return []TranscriptTurn{}, nil
	}
	sess, err := m.store.Load(ctx, sessionID)
	if err != nil || sess == nil {
		return []TranscriptTurn{}, err
	}
	turns := sess.Transcript()
	if turns == nil {
		return []TranscriptTurn{}, nil
	}
	return turns, nil
}
