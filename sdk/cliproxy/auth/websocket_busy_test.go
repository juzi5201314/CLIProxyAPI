package auth

import (
	"testing"
	"time"
)

func TestWebsocketAccountBusyBackoff(t *testing.T) {
	withQuotaCooldownEnabled(t)
	m := NewManager(nil, nil, nil)
	const model = "busy-test"
	a := &Auth{ID: t.Name(), Provider: "codex", Status: StatusActive}
	if _, err := m.Register(WithSkipPersist(t.Context()), a); err != nil {
		t.Fatal(err)
	}
	for _, seconds := range []int{5, 10, 20, 30, 30} {
		busy := NewWebsocketAccountBusyError(a, model, time.Now())
		if got := *busy.RetryAfter(); got != time.Duration(seconds)*time.Second {
			t.Fatalf("retry after = %v, want %ds", got, seconds)
		}
		m.MarkResult(t.Context(), Result{
			AuthID: a.ID, Provider: a.Provider, Model: model,
			Error: resultErrorFromError(busy), RetryAfter: busy.RetryAfter(),
		})
		a, _ = m.GetByID(a.ID)
	}
	state := a.ModelStates[model]
	if state.Quota.Exceeded || state.Quota.BackoffLevel != 0 || a.Quota.Exceeded {
		t.Fatal("busy responses must not consume quota backoff")
	}
	if got := *NewWebsocketAccountBusyError(a, model, state.UpdatedAt.Add(time.Minute)).RetryAfter(); got != 5*time.Second {
		t.Fatalf("expected backoff reset after a quiet minute, got %v", got)
	}
	if got := *NewWebsocketAccountBusyError(a, "other", time.Now()).RetryAfter(); got != 5*time.Second {
		t.Fatalf("backoff leaked across models: %v", got)
	}
}
