package auth

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executionregistry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

type requestScopedRetryClock struct {
	*fakeContinuityClock
	waits  []time.Duration
	cancel context.CancelFunc
}

func (c *requestScopedRetryClock) Wait(ctx context.Context, duration time.Duration) error {
	c.waits = append(c.waits, duration)
	if c.cancel != nil && len(c.waits) == 2 {
		c.cancel()
	}
	return c.fakeContinuityClock.Wait(ctx, duration)
}

func TestRequestScopedErrors_RetryCurrentCredential(t *testing.T) {
	previous := quotaCooldownDisabled.Load()
	quotaCooldownDisabled.Store(false)
	t.Cleanup(func() { quotaCooldownDisabled.Store(previous) })

	for _, homeEnabled := range []bool{false, true} {
		mode := "local"
		if homeEnabled {
			mode = "home"
		}
		for _, path := range []string{"execute", "count", "stream-start", "stream-bootstrap", "stream-after-output"} {
			for _, outcome := range []string{"success", "cancel", "different-error"} {
				if path == "stream-after-output" && outcome != "success" {
					continue
				}
				t.Run(mode+"/"+path+"/"+outcome, func(t *testing.T) {
					ctx, cancel := context.WithCancel(context.Background())
					defer cancel()
					clock := &requestScopedRetryClock{fakeContinuityClock: newFakeContinuityClock(time.Now())}
					if outcome == "cancel" {
						clock.cancel = cancel
					}
					manager := NewManager(nil, nil, nil)
					manager.SetContinuityClockForTest(clock)
					manager.SetRetryConfig(0, 0, 1)
					manager.SetConfig(&internalconfig.Config{Home: internalconfig.HomeConfig{Enabled: homeEnabled}})
					metadata := map[string]any{
						"request_retry": 0,
						"request_scoped_errors": []internalconfig.RequestScopedErrorRule{{
							Status:               http.StatusServiceUnavailable,
							Match:                []string{"Request body buffering capacity is exhausted"},
							Action:               RequestScopedActionRetryCurrent,
							RetryIntervalSeconds: 7,
						}},
					}
					provider, model := "home-retry-contract", "retry-current-model"
					dispatcher := &retryContractHomeDispatcher{authIDs: []string{"retry-current-a", "retry-current-b"}, metadata: metadata}
					if homeEnabled {
						manager.PublishHomeDispatch(dispatcher, executionregistry.New(), 1)
					} else {
						reg := registry.GetGlobalRegistry()
						for _, id := range dispatcher.authIDs {
							reg.RegisterClient(id, provider, []*registry.ModelInfo{{ID: model}})
							t.Cleanup(func() { reg.UnregisterClient(id) })
							if _, errRegister := manager.Register(ctx, &Auth{ID: id, Provider: provider, Status: StatusActive, Metadata: metadata}); errRegister != nil {
								t.Fatal(errRegister)
							}
						}
					}

					var attempted []string
					retryAfter := time.Hour
					matchedErr := customStatusError{code: http.StatusServiceUnavailable, msg: `{"error":{"code":"model_not_found","message":"Request body buffering capacity is exhausted; retry later"}}`, retryAfter: &retryAfter}
					attempt := func(attemptCtx context.Context, auth *Auth, _ cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
						cliproxyexecutor.MarkUpstreamAttempt(attemptCtx)
						attempted = append(attempted, auth.ID)
						if len(attempted) > 1 && pinnedAuthIDFromMetadata(opts.Metadata) != attempted[0] {
							t.Fatalf("retry is not pinned to %s: %v", attempted[0], opts.Metadata)
						}
						if len(attempted) == 1 && homeEnabled {
							dispatcher.authIDs = []string{"retry-current-b", "retry-current-a"}
						}
						if len(attempted) <= 5 {
							return cliproxyexecutor.Response{}, matchedErr
						}
						if outcome == "different-error" {
							return cliproxyexecutor.Response{}, customStatusError{code: http.StatusBadRequest, msg: "different error"}
						}
						return cliproxyexecutor.Response{Payload: []byte(`{"ok":true}`)}, nil
					}
					executor := &mockCustomErrorExecutor{identifier: provider, executeFn: attempt, countFn: attempt}
					executor.streamFn = func(attemptCtx context.Context, auth *Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
						_, errAttempt := attempt(attemptCtx, auth, req, opts)
						if errAttempt != nil && path == "stream-start" {
							return nil, errAttempt
						}
						chunks := make(chan cliproxyexecutor.StreamChunk, 2)
						if errAttempt == nil || path == "stream-after-output" {
							chunks <- cliproxyexecutor.StreamChunk{Payload: []byte(`{"ok":true}`)}
						}
						if errAttempt != nil {
							chunks <- cliproxyexecutor.StreamChunk{Err: errAttempt}
						}
						close(chunks)
						return &cliproxyexecutor.StreamResult{Chunks: chunks}, nil
					}
					manager.RegisterExecutor(executor)

					opts := cliproxyexecutor.Options{Metadata: map[string]any{"caller": "unchanged"}}
					var errExecute error
					switch path {
					case "execute", "count":
						var response cliproxyexecutor.Response
						if path == "count" {
							response, errExecute = manager.ExecuteCount(ctx, []string{provider}, cliproxyexecutor.Request{Model: model}, opts)
						} else {
							response, errExecute = manager.Execute(ctx, []string{provider}, cliproxyexecutor.Request{Model: model}, opts)
						}
						if outcome == "success" && string(response.Payload) != `{"ok":true}` {
							t.Fatalf("response = %s, error = %v", response.Payload, errExecute)
						}
					default:
						opts.Stream = true
						var stream *cliproxyexecutor.StreamResult
						stream, errExecute = manager.ExecuteStream(ctx, []string{provider}, cliproxyexecutor.Request{Model: model}, opts)
						if errExecute == nil {
							var payload []byte
							for chunk := range stream.Chunks {
								payload = append(payload, chunk.Payload...)
								if chunk.Err != nil {
									errExecute = chunk.Err
								}
							}
							if outcome == "success" && string(payload) != `{"ok":true}` {
								t.Fatalf("stream payload = %s", payload)
							}
						}
					}

					wantAttempts, wantWaits := 6, 5
					switch {
					case path == "stream-after-output":
						wantAttempts, wantWaits = 1, 0
						if statusCodeFromError(errExecute) != http.StatusServiceUnavailable {
							t.Fatalf("stream error = %v, want original failure after output", errExecute)
						}
					case outcome == "cancel":
						wantAttempts, wantWaits = 2, 2
						if !errors.Is(errExecute, context.Canceled) {
							t.Fatalf("error = %v, want cancellation", errExecute)
						}
					case outcome == "different-error":
						if statusCodeFromError(errExecute) != http.StatusBadRequest {
							t.Fatalf("error = %v, want nonmatching error", errExecute)
						}
					case errExecute != nil:
						t.Fatalf("execution error = %v", errExecute)
					}
					if len(attempted) != wantAttempts || len(clock.waits) != wantWaits {
						t.Fatalf("attempts = %v, waits = %v; want %d attempts, %d waits", attempted, clock.waits, wantAttempts, wantWaits)
					}
					for _, id := range attempted {
						if id != attempted[0] {
							t.Fatalf("credential changed during retries: %v", attempted)
						}
					}
					for _, interval := range clock.waits {
						if interval != 7*time.Second {
							t.Fatalf("wait = %s, want fixed 7s despite upstream Retry-After", interval)
						}
					}
					if pinnedAuthIDFromMetadata(opts.Metadata) != "" {
						t.Fatal("retry mutated caller metadata")
					}
					if !homeEnabled && outcome != "different-error" {
						auth, _ := manager.GetByID(attempted[0])
						if auth.Unavailable || !auth.NextRetryAfter.IsZero() {
							t.Fatalf("request-scoped retry entered cooldown: %+v", auth)
						}
					}
				})
			}
		}
	}
}

func TestRequestScopedErrors_RetryCurrentIntervalAndRuleOrder(t *testing.T) {
	for _, seconds := range []int{0, -1, 1, 7, int(^uint(0) >> 1)} {
		rule := internalconfig.RequestScopedErrorRule{Status: 503, Match: []string{"retry"}, Action: " RETRY-CURRENT ", RetryIntervalSeconds: seconds}
		auth := &Auth{Metadata: map[string]any{"request_scoped_errors": []internalconfig.RequestScopedErrorRule{
			rule,
			{Status: 503, Match: []string{"retry"}, Action: RequestScopedActionStop},
		}}}
		action, interval, matched := matchRequestScopedErrorActionWithRetry(auth, customStatusError{code: 503, msg: "retry"}, nil)
		if !matched || action != RequestScopedActionRetryCurrent || interval <= 0 {
			t.Fatalf("seconds %d: action = %q, interval = %s, matched = %v", seconds, action, interval, matched)
		}
		if seconds <= 0 && interval != 5*time.Second {
			t.Fatalf("seconds %d: default interval = %s, want 5s", seconds, interval)
		}
		if seconds == 7 && interval != 7*time.Second {
			t.Fatalf("configured interval = %s, want 7s", interval)
		}
		cloned := ResolveRequestScopedErrorRules(auth, nil)
		if cloned[0].RetryIntervalSeconds != seconds {
			t.Fatalf("cloning lost retry interval: %+v", cloned[0])
		}
	}
}
