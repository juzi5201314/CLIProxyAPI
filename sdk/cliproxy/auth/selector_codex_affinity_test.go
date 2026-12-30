package auth_test

import (
	"net/http"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

func TestCodexSessionAffinityAcrossTransports(t *testing.T) {
	const model = "gpt-test"
	pool := []*auth.Auth{{ID: "a", Provider: "codex"}, {ID: "b", Provider: "codex"}}
	for _, tc := range []struct {
		name    string
		wsFirst bool
	}{
		{"HTTP to WebSocket", false},
		{"WebSocket to HTTP", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selector := auth.NewSessionAffinitySelector(&auth.RoundRobinSelector{})
			t.Cleanup(selector.Stop)
			var bound string
			for i, ws := range []bool{tc.wsFirst, !tc.wsFirst, tc.wsFirst} {
				ctx := t.Context()
				opts := executor.Options{
					Headers:         http.Header{"User-Agent": {"codex-tui/0.147.0"}},
					OriginalRequest: []byte(`{"prompt_cache_key":"ses_example"}`),
					Metadata:        make(map[string]any),
				}
				if ws {
					ctx = executor.WithDownstreamWebsocket(ctx)
					opts.Headers.Set("Session-Id", "ses_example")
					opts.Headers.Set("Thread-Id", "ses_example")
					opts.OriginalRequest = []byte(`{"type":"response.create"}`)
				} else if id := auth.ExplicitRequestSessionID(opts.Headers, opts.OriginalRequest, opts.Metadata); id != "" {
					t.Fatalf("cache key granted provider-state identity %q", id)
				}
				picked, err := selector.Pick(ctx, "mixed", model, opts, pool)
				if err != nil {
					t.Fatal(err)
				}
				if i == 0 {
					bound = picked.ID
					if _, state := selector.LookupAffinity("codex", "other-model", "ses_example"); state != "unbound" {
						t.Fatalf("binding leaked to another model: %s", state)
					}
				} else if picked.ID != bound {
					t.Fatalf("turn %d (ws=%v) picked %q, want %q", i+1, ws, picked.ID, bound)
				}
				result := auth.Result{Provider: picked.Provider, Model: model, AuthID: picked.ID, Options: opts, Success: i < 2}
				if !result.Success {
					result.Error = &auth.Error{HTTPStatus: http.StatusTooManyRequests}
				}
				selector.OnResult(result)
			}
			if id, state := selector.LookupAffinity("codex", model, "ses_example"); state != "unbound" {
				t.Fatalf("credential failure left a stale binding: %s (%s)", id, state)
			}
		})
	}
}

func TestCodexSessionAffinityIsolation(t *testing.T) {
	const model = "gpt-test"
	pool := []*auth.Auth{{ID: "a", Provider: "codex"}, {ID: "b", Provider: "codex"}}
	for _, tc := range []struct {
		name    string
		headers http.Header
		scope   string
	}{
		{"other caller", http.Header{"User-Agent": {"codex-tui/1"}}, "other"},
		{"generic cache key", http.Header{"User-Agent": {"other-client/1"}}, "caller"},
		{"different explicit session", http.Header{"User-Agent": {"codex-tui/1"}, "Session-Id": {"other"}}, "caller"},
		{"child thread", http.Header{"User-Agent": {"codex-tui/1"}, "Session-Id": {"root"}, "Thread-Id": {"child"}}, "caller"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inherit := false
			selector := auth.NewSessionAffinitySelectorWithConfig(auth.SessionAffinityConfig{SubagentAffinity: &inherit})
			t.Cleanup(selector.Stop)
			pick := func(headers http.Header, scope string) string {
				t.Helper()
				picked, err := selector.Pick(t.Context(), "mixed", model, executor.Options{
					Headers:         headers,
					OriginalRequest: []byte(`{"prompt_cache_key":"root"}`),
					Metadata:        map[string]any{executor.CallerScopeMetadataKey: scope},
				}, pool)
				if err != nil {
					t.Fatal(err)
				}
				return picked.ID
			}
			first := pick(http.Header{"Session-Id": {"root"}}, "caller")
			if next := pick(tc.headers, tc.scope); next == first {
				t.Fatalf("independent request reused the root binding %q", first)
			}
		})
	}
}

func TestCodexSessionAffinityCacheKeyHierarchy(t *testing.T) {
	headers := http.Header{"User-Agent": {"codex_cli_rs/1"}}
	for _, tc := range []struct{ body, primary, fallback string }{
		{`{"promptCacheKey":"child","parent_session_id":"root"}`, "codex:child", "codex:root"},
		{`{"prompt_cache_key":"root","conversation":"c"}`, "codex:root", "conv:c"},
		{`{"prompt_cache_key":"root:agent:child"}`, "pck:root:agent:child", ""},
	} {
		primary, fallback := auth.ExtractSessionIDs(headers, []byte(tc.body), nil)
		if primary != tc.primary || fallback != tc.fallback {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", tc.body, primary, fallback, tc.primary, tc.fallback)
		}
	}
}
