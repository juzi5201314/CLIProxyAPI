package executor

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/gorilla/websocket"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

type capturedCodexAttempt struct {
	path           string
	xSessionID     string
	sessionID      string
	threadID       string
	windowID       string
	promptCacheKey string
	effort         string
}

func codexCompletedSSE() string {
	return "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ok\",\"model\":\"gpt-5.4\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"id\":\"msg_1\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}],\"usage\":{\"input_tokens\":1,\"output_tokens\":1,\"total_tokens\":2}}}\n\n"
}

func resetCodexSessionRotatorForTest(t *testing.T) {
	t.Helper()
	orig := helps.GlobalCodexSessionRotator
	helps.GlobalCodexSessionRotator = helps.NewCodexSessionRotator(0, 0, nil, nil)
	t.Cleanup(func() {
		helps.GlobalCodexSessionRotator = orig
	})
}

func TestCodexExecutorSessionRotation_DisabledByDefault(t *testing.T) {
	resetCodexSessionRotatorForTest(t)
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"本会话累计调用已达 100 次上限，请新开会话继续","type":"invalid_request_error"}}`))
	}))
	defer srv.Close()

	cfg := &config.Config{
		SDKConfig: config.SDKConfig{DisableImageGeneration: config.DisableImageGenerationAll},
		CodexKey:  []config.CodexKey{{APIKey: "test-key", BaseURL: srv.URL}},
	}
	auth := &cliproxyauth.Auth{ID: "codex-default-off", Provider: "codex", Attributes: map[string]string{"api_key": "test-key", "base_url": srv.URL}}
	req := cliproxyexecutor.Request{Model: "gpt-5.4", Payload: []byte(`{"model":"gpt-5.4","prompt_cache_key":"pck-off","input":[{"role":"user","content":"hi"}]}`)}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse}

	if _, err := NewCodexExecutor(cfg).Execute(context.Background(), auth, req, opts); err == nil {
		t.Fatal("expected 400 error when rotation is disabled by default")
	}
	if calls != 1 {
		t.Fatalf("upstream calls = %d, want 1", calls)
	}
}

func TestCodexExecutorSessionRotation_ExecuteStreamCompactAndPersist(t *testing.T) {
	resetCodexSessionRotatorForTest(t)
	var mu sync.Mutex
	var attempts []capturedCodexAttempt
	failSessions := map[string]string{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		a := capturedCodexAttempt{
			path:           r.URL.Path,
			xSessionID:     r.Header.Get("X-Session-Id"),
			sessionID:      r.Header.Get("Session-Id"),
			threadID:       r.Header.Get("Thread-Id"),
			windowID:       r.Header.Get("X-Codex-Window-Id"),
			promptCacheKey: ojson.GetBytesNoCopy(raw, "prompt_cache_key").String(),
			effort:         ojson.GetBytesNoCopy(raw, "reasoning.effort").String(),
		}
		mu.Lock()
		attempts = append(attempts, a)
		msg, shouldFail := failSessions[a.xSessionID]
		if !shouldFail {
			msg, shouldFail = failSessions[a.promptCacheKey]
		}
		mu.Unlock()
		if shouldFail {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"` + msg + `","type":"invalid_request_error"}}`))
			return
		}
		if r.URL.Path == "/responses/compact" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"resp_cmp","object":"response.compaction","output":[]}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(codexCompletedSSE()))
	}))
	defer srv.Close()

	cfg := &config.Config{
		SDKConfig: config.SDKConfig{DisableImageGeneration: config.DisableImageGenerationAll},
		CodexKey: []config.CodexKey{{
			APIKey:                   "test-key",
			BaseURL:                  srv.URL,
			RotateSessionOnTurnLimit: true,
			Headers:                  map[string]string{"X-Session-Id": "$X-Session-Id"},
		}},
		Payload: config.PayloadConfig{
			Override: []config.PayloadRule{{
				Models: []config.PayloadModelRule{{Name: "gpt-5.4", Protocol: "codex"}},
				Params: map[string]any{"reasoning.effort": "low"},
			}},
		},
	}
	auth := &cliproxyauth.Auth{
		ID:       "codex-rotate-on",
		Provider: "codex",
		Attributes: map[string]string{
			"api_key":  "test-key",
			"base_url": srv.URL,
			cliproxyauth.AttributeCodexRotateSessionOnTurnLimit: "true",
			"header:X-Session-Id":                               "$X-Session-Id",
		},
	}
	exec := NewCodexExecutor(cfg)
	req := cliproxyexecutor.Request{Model: "gpt-5.4", Payload: []byte(`{"model":"gpt-5.4","prompt_cache_key":"pck-1","input":[{"role":"user","content":"hi"}]}`)}
	opts := cliproxyexecutor.Options{
		SourceFormat: sdktranslator.FormatOpenAIResponse,
		Headers:      http.Header{"X-Session-Id": {"zcode-session-1"}},
	}

	failSessions["zcode-session-1"] = `当前会话模型已回复 105 轮，达到上限\n。`
	if _, err := exec.Execute(context.Background(), auth, req, opts); err != nil {
		t.Fatalf("Execute() failed: %v", err)
	}
	if len(attempts) != 2 {
		t.Fatalf("attempts after first Execute = %d, want 2", len(attempts))
	}
	rotated1 := attempts[1].xSessionID
	if rotated1 == "" || rotated1 == "zcode-session-1" {
		t.Fatalf("expected rotated X-Session-Id, got %q", rotated1)
	}
	if attempts[1].sessionID != rotated1 || attempts[1].promptCacheKey != rotated1 {
		t.Fatalf("expected consistent rotated IDs, got %+v", attempts[1])
	}
	if attempts[1].effort != "low" {
		t.Fatalf("payload override reasoning.effort = %q, want low", attempts[1].effort)
	}

	// Next request reuses rotated1 immediately on the first attempt.
	streamRes, err := exec.ExecuteStream(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream() failed: %v", err)
	}
	for chunk := range streamRes.Chunks {
		if chunk.Err != nil {
			t.Fatalf("stream chunk err: %v", chunk.Err)
		}
	}
	if len(attempts) != 3 || attempts[2].xSessionID != rotated1 || attempts[2].promptCacheKey != rotated1 {
		t.Fatalf("expected third attempt to reuse %q, got %+v", rotated1, attempts)
	}

	// When rotated1 hits the limit on /responses/compact, it rotates again to rotated2.
	mu.Lock()
	failSessions[rotated1] = "本会话累计调用已达 100 次上限，请新开会话继续"
	mu.Unlock()
	compactOpts := opts
	compactOpts.Alt = "responses/compact"
	if _, err := exec.Execute(context.Background(), auth, req, compactOpts); err != nil {
		t.Fatalf("compact Execute() failed: %v", err)
	}
	if len(attempts) != 5 {
		t.Fatalf("attempts after compact = %d, want 5", len(attempts))
	}
	rotated2 := attempts[4].xSessionID
	if rotated2 == "" || rotated2 == "zcode-session-1" || rotated2 == rotated1 {
		t.Fatalf("expected second rotation distinct from %q, got %q", rotated1, rotated2)
	}
}

func TestCodexExecutorSessionRotation_DoesNotRetryOther400OrNonCodexAPIKey(t *testing.T) {
	resetCodexSessionRotatorForTest(t)
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"maximum context length exceeded: too many tokens","type":"invalid_request_error","code":"context_length_exceeded"}}`))
	}))
	defer srv.Close()

	cfg := &config.Config{
		SDKConfig: config.SDKConfig{DisableImageGeneration: config.DisableImageGenerationAll},
		CodexKey:  []config.CodexKey{{APIKey: "test-key", BaseURL: srv.URL, RotateSessionOnTurnLimit: true}},
	}
	apiAuth := &cliproxyauth.Auth{
		ID:       "codex-other-400",
		Provider: "codex",
		Attributes: map[string]string{
			"api_key":  "test-key",
			"base_url": srv.URL,
			cliproxyauth.AttributeCodexRotateSessionOnTurnLimit: "true",
		},
	}
	req := cliproxyexecutor.Request{Model: "gpt-5.4", Payload: []byte(`{"model":"gpt-5.4","prompt_cache_key":"pck-1","input":[{"role":"user","content":"hi"}]}`)}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse}

	if _, err := NewCodexExecutor(cfg).Execute(context.Background(), apiAuth, req, opts); err == nil {
		t.Fatal("expected context length 400 to fail")
	}
	if calls != 1 {
		t.Fatalf("expected 1 call for non-session-limit 400, got %d", calls)
	}

	// Non-API-key (OAuth) and non-Codex providers must never rotate.
	oauthAuth := &cliproxyauth.Auth{
		ID:         "codex-oauth",
		Provider:   "codex",
		Metadata:   map[string]any{"access_token": "oauth-token"},
		Attributes: map[string]string{cliproxyauth.AttributeCodexRotateSessionOnTurnLimit: "true"},
	}
	if codexRotateSessionOnTurnLimitEnabled(cfg, oauthAuth) {
		t.Fatal("OAuth credential must not enable session rotation")
	}
	xaiAuth := &cliproxyauth.Auth{
		ID:       "xai-key",
		Provider: "xai",
		Attributes: map[string]string{
			"api_key":  "xai-key",
			"base_url": srv.URL,
			cliproxyauth.AttributeCodexRotateSessionOnTurnLimit: "true",
		},
	}
	if codexRotateSessionOnTurnLimitEnabled(cfg, xaiAuth) {
		t.Fatal("xAI credential must not enable session rotation")
	}
}

func TestCodexExecutorSessionRotation_PinnedPayloadOverrideStopsWithoutLoop(t *testing.T) {
	resetCodexSessionRotatorForTest(t)
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"本会话累计调用已达 100 次上限，请新开会话继续","type":"invalid_request_error"}}`))
	}))
	defer srv.Close()

	cfg := &config.Config{
		SDKConfig: config.SDKConfig{DisableImageGeneration: config.DisableImageGenerationAll},
		CodexKey:  []config.CodexKey{{APIKey: "test-key", BaseURL: srv.URL, RotateSessionOnTurnLimit: true}},
		Payload: config.PayloadConfig{
			Override: []config.PayloadRule{{
				Models: []config.PayloadModelRule{{Name: "gpt-5.4", Protocol: "codex"}},
				Params: map[string]any{"prompt_cache_key": "pinned-by-user"},
			}},
		},
	}
	auth := &cliproxyauth.Auth{
		ID:       "codex-pinned",
		Provider: "codex",
		Attributes: map[string]string{
			"api_key":  "test-key",
			"base_url": srv.URL,
			cliproxyauth.AttributeCodexRotateSessionOnTurnLimit: "true",
		},
	}
	req := cliproxyexecutor.Request{Model: "gpt-5.4", Payload: []byte(`{"model":"gpt-5.4","prompt_cache_key":"pck-1","input":[{"role":"user","content":"hi"}]}`)}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse}

	if _, err := NewCodexExecutor(cfg).Execute(context.Background(), auth, req, opts); err == nil {
		t.Fatal("expected 400 error when payload override keeps session unchanged")
	}
	if calls != 2 {
		t.Fatalf("expected at most 2 calls (initial + 1 fresh retry), got %d", calls)
	}
}

func TestCodexExecutorSessionRotation_BufferedTerminal400Retries(t *testing.T) {
	resetCodexSessionRotatorForTest(t)
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		pck := ojson.GetBytesNoCopy(raw, "prompt_cache_key").String()
		mu.Lock()
		seen = append(seen, pck)
		first := len(seen) == 1
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if first {
			_, _ = w.Write([]byte("data: {\"type\":\"response.failed\",\"response\":{\"error\":{\"message\":\"当前会话模型已回复 105 轮，达到上限。\",\"type\":\"invalid_request_error\"}}}\n\n"))
			return
		}
		_, _ = w.Write([]byte(codexCompletedSSE()))
	}))
	defer srv.Close()

	cfg := &config.Config{
		SDKConfig: config.SDKConfig{DisableImageGeneration: config.DisableImageGenerationAll},
		Codex:     config.CodexConfig{StreamBootstrapBuffering: true},
		CodexKey:  []config.CodexKey{{APIKey: "test-key", BaseURL: srv.URL, RotateSessionOnTurnLimit: true}},
	}
	auth := &cliproxyauth.Auth{
		ID:       "codex-buf",
		Provider: "codex",
		Attributes: map[string]string{
			"api_key":  "test-key",
			"base_url": srv.URL,
			cliproxyauth.AttributeCodexRotateSessionOnTurnLimit: "true",
		},
	}
	req := cliproxyexecutor.Request{Model: "gpt-5.4", Payload: []byte(`{"model":"gpt-5.4","prompt_cache_key":"pck-buf","input":[{"role":"user","content":"hi"}]}`)}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse}

	res, err := NewCodexExecutor(cfg).ExecuteStream(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream() failed: %v", err)
	}
	var out strings.Builder
	for chunk := range res.Chunks {
		if chunk.Err != nil {
			t.Fatalf("unexpected stream error: %v", chunk.Err)
		}
		out.Write(chunk.Payload)
	}
	if len(seen) != 2 || seen[0] != "pck-buf" || seen[1] == "" || seen[1] == "pck-buf" {
		t.Fatalf("unexpected prompt_cache_key sequence: %v", seen)
	}
	if !strings.Contains(out.String(), "response.completed") {
		t.Fatalf("expected completed SSE event, got %s", out.String())
	}
}

func TestCodexHTTPRelaySessionRotation(t *testing.T) {
	resetCodexSessionRotatorForTest(t)
	var mu sync.Mutex
	var seen []string
	upgrader := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, msg, errRead := conn.ReadMessage()
		if errRead != nil {
			return
		}
		pck := ojson.GetBytesNoCopy(msg, "prompt_cache_key").String()
		mu.Lock()
		seen = append(seen, pck)
		first := len(seen) == 1
		mu.Unlock()
		if first {
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"error","status":400,"error":{"message":"本会话累计调用已达 100 次上限，请新开会话继续","type":"invalid_request_error"}}`))
			return
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"resp-1","model":"gpt-5.4","status":"in_progress","output":[]}}`))
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"resp-1","model":"gpt-5.4","status":"completed","output":[{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}`))
	}))
	defer srv.Close()

	cfg := &config.Config{
		SDKConfig: config.SDKConfig{DisableImageGeneration: config.DisableImageGenerationAll},
		CodexKey:  []config.CodexKey{{APIKey: "test", BaseURL: srv.URL, WebsocketRelay: true, RotateSessionOnTurnLimit: true}},
	}
	pool := newCodexHTTPRelayPool()
	configureCodexHTTPRelayPool(pool, cfg)
	ws := NewCodexWebsocketsExecutor(cfg)
	ws.store = &codexWebsocketSessionStore{sessions: make(map[string]*codexWebsocketSession)}
	exec := &CodexAutoExecutor{httpExec: NewCodexExecutor(cfg), wsExec: ws, relayPool: pool}
	t.Cleanup(func() { exec.CloseExecutionSession(cliproxyauth.CloseAllExecutionSessionsID) })
	auth := &cliproxyauth.Auth{
		ID:       t.Name(),
		Provider: "codex",
		Attributes: map[string]string{
			"api_key":         "test",
			"base_url":        srv.URL,
			"websocket_relay": "true",
			cliproxyauth.AttributeCodexRotateSessionOnTurnLimit: "true",
		},
	}
	req := cliproxyexecutor.Request{Model: "gpt-5.4", Payload: []byte(`{"model":"gpt-5.4","input":[{"role":"user","content":"hi"}]}`)}
	opts := cliproxyexecutor.Options{
		SourceFormat: sdktranslator.FormatOpenAIResponse,
		Headers:      http.Header{"X-Session-Id": {"relay-sess-1"}},
		Metadata:     map[string]any{cliproxyexecutor.CallerScopeMetadataKey: "caller"},
	}

	if _, err := exec.Execute(context.Background(), auth, req, opts); err != nil {
		t.Fatalf("relay Execute() failed: %v", err)
	}
	if len(seen) != 2 || seen[0] == "" || seen[1] == "" || seen[0] == seen[1] {
		t.Fatalf("expected relay rotation on retry, got %v", seen)
	}
}

func TestCodexExecutorSessionRotation_ProactiveMaxTurnsAndFallback(t *testing.T) {
	resetCodexSessionRotatorForTest(t)
	var mu sync.Mutex
	var seen []string
	fail500Once := true
	fail400Once := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sid := r.Header.Get("X-Session-Id")
		pck := ojson.GetBytesNoCopy(raw, "prompt_cache_key").String()
		if sid != "" && pck != "" && len(seen) >= 3 && sid != pck {
			t.Errorf("expected consistent rotated IDs, header=%q body=%q", sid, pck)
		}
		mu.Lock()
		seen = append(seen, sid)
		should500 := len(seen) == 2 && fail500Once
		if should500 {
			fail500Once = false
		}
		should400 := len(seen) == 6 && fail400Once
		if should400 {
			fail400Once = false
		}
		mu.Unlock()
		if should500 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"transient upstream error"}}`))
			return
		}
		if should400 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"本会话累计调用已达 100 次上限，请新开会话继续（前面已合格记录不受影响）","type":"invalid_request_error"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(codexCompletedSSE()))
	}))
	defer srv.Close()

	cfg := &config.Config{
		SDKConfig: config.SDKConfig{DisableImageGeneration: config.DisableImageGenerationAll},
		CodexKey: []config.CodexKey{{
			APIKey:                   "test-key",
			BaseURL:                  srv.URL,
			RotateSessionOnTurnLimit: true,
			RotateSessionMaxTurns:    2,
			Headers:                  map[string]string{"X-Session-Id": "$X-Session-Id"},
		}},
	}
	auth := &cliproxyauth.Auth{
		ID:       "codex-proactive",
		Provider: "codex",
		Attributes: map[string]string{
			"api_key":  "test-key",
			"base_url": srv.URL,
			cliproxyauth.AttributeCodexRotateSessionOnTurnLimit: "true",
			cliproxyauth.AttributeCodexRotateSessionMaxTurns:    "2",
			"header:X-Session-Id":                               "$X-Session-Id",
		},
	}
	exec := NewCodexExecutor(cfg)
	req := cliproxyexecutor.Request{Model: "gpt-5.4", Payload: []byte(`{"model":"gpt-5.4","prompt_cache_key":"pck-pro","input":[{"role":"user","content":"hi"}]}`)}
	opts := cliproxyexecutor.Options{
		SourceFormat: sdktranslator.FormatOpenAIResponse,
		Headers:      http.Header{"X-Session-Id": {"zcode-proactive"}},
	}

	// req 1 -> 200 (zcode-proactive, count=1)
	if _, err := exec.Execute(context.Background(), auth, req, opts); err != nil {
		t.Fatalf("Execute #1 failed: %v", err)
	}
	// req 2 -> 500 (zcode-proactive, count stays 1 because only 2xx counts!)
	if _, err := exec.Execute(context.Background(), auth, req, opts); err == nil {
		t.Fatal("expected Execute #2 to fail with 500")
	}
	// req 3 -> 200 (still zcode-proactive, count=2)
	// req 4 -> 200 (rotated1, count=1)
	// req 5 -> 200 (rotated1, count=2)
	// req 6 -> 400 fallback (rotated2) -> retry 200 (rotated3, count=1)
	// req 7 -> 200 (reuses rotated3, count=2)
	for i := 3; i <= 7; i++ {
		if _, err := exec.Execute(context.Background(), auth, req, opts); err != nil {
			t.Fatalf("Execute #%d failed: %v", i, err)
		}
	}
	if len(seen) != 8 {
		t.Fatalf("upstream calls = %d, want 8; seen=%v", len(seen), seen)
	}
	if seen[0] != "zcode-proactive" || seen[1] != "zcode-proactive" || seen[2] != "zcode-proactive" {
		t.Fatalf("500 must not count toward rotation threshold, got %v", seen[:3])
	}
	r1 := seen[3]
	if r1 == "" || r1 == "zcode-proactive" || seen[4] != r1 {
		t.Fatalf("calls 4-5 should share first rotated id, got %v", seen[3:5])
	}
	r2 := seen[5]
	r3 := seen[6]
	if r2 == "" || r2 == r1 || r2 == "zcode-proactive" {
		t.Fatalf("call 6 should rotate proactively to r2, got %v", seen)
	}
	if r3 == "" || r3 == r2 || r3 == r1 || r3 == "zcode-proactive" || seen[7] != r3 {
		t.Fatalf("call 6 fallback should rotate to r3 and call 8 should reuse r3, got %v", seen)
	}
}
