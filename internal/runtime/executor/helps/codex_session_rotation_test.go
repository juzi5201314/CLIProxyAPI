package helps

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
)

func TestIsCodexSessionTurnLimitError(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{
			name:   "user example chinese reply rounds with newline",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"当前会话模型已回复 105 轮，达到上限\n。","type":"invalid_request_error"}}`,
			want:   true,
		},
		{
			name:   "user example chinese cumulative calls",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"本会话累计调用已达 100 次上限，请新开会话继续","type":"invalid_request_error"}}`,
			want:   true,
		},
		{
			name:   "real rollout chinese cumulative calls with suffix",
			status: http.StatusBadRequest,
			body:   `{"error":{"code":"invalid_request_error","message":"本会话累计调用已达 100 次上限，请新开会话继续（前面已合格记录不受影响）","type":"invalid_request_error"},"status":400,"type":"error"}`,
			want:   true,
		},
		{
			name:   "chinese concise count without limit keyword",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"本会话请求次数已达 100 次，请新开会话"}}`,
			want:   true,
		},
		{
			name:   "chinese session max requests",
			status: http.StatusBadRequest,
			body:   `{"message":"单会话最大请求数已达上限 (100/100)"}`,
			want:   true,
		},
		{
			name:   "chinese conversation turns exceeded",
			status: http.StatusBadRequest,
			body:   `{"error":"对话轮数已超出上限，请重新开始对话"}`,
			want:   true,
		},
		{
			name:   "chinese explicit new session after limit",
			status: http.StatusBadRequest,
			body:   `{"detail":"当前会话已达上限，请新开会话继续"}`,
			want:   true,
		},
		{
			name:   "english session turn limit",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"Session turn limit reached (100/100). Please start a new session.","type":"invalid_request_error"}}`,
			want:   true,
		},
		{
			name:   "english too many requests in session",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"Too many requests in this session. Please start a new conversation."}}`,
			want:   true,
		},
		{
			name:   "english reached numeric turns",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"Current session has reached 105 turns."}}`,
			want:   true,
		},
		{
			name:   "english limited to 100 requests",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"This session is limited to 100 requests."}}`,
			want:   true,
		},
		{
			name:   "explicit dedicated error code",
			status: http.StatusBadRequest,
			body:   `{"error":{"code":"session_turn_limit_exceeded","message":"limit hit"}}`,
			want:   true,
		},
		{
			name:   "short plain text body",
			status: http.StatusBadRequest,
			body:   "当前会话模型已回复 105 轮，达到上限。",
			want:   true,
		},
		{
			name:   "non 400 status rejected",
			status: http.StatusTooManyRequests,
			body:   `{"error":{"message":"本会话累计调用已达 100 次上限，请新开会话继续"}}`,
			want:   false,
		},
		{
			name:   "context length rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"code":"context_length_exceeded","message":"maximum context length is 128000 tokens"}}`,
			want:   false,
		},
		{
			name:   "chinese context length rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"当前会话上下文长度超出限制"}}`,
			want:   false,
		},
		{
			name:   "chinese token limit rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"当前会话 token 数达到上限"}}`,
			want:   false,
		},
		{
			name:   "conversation too long rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"Conversation is too long, please start a new conversation."}}`,
			want:   false,
		},
		{
			name:   "chinese conversation too long rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"对话过长，请新开会话"}}`,
			want:   false,
		},
		{
			name:   "daily key limit rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"API Key 每日调用次数已达 100 次上限"}}`,
			want:   false,
		},
		{
			name:   "session daily limit rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"当前会话已达到每日请求上限"}}`,
			want:   false,
		},
		{
			name:   "concurrency limit rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"当前会话并发请求数已达上限"}}`,
			want:   false,
		},
		{
			name:   "english concurrent requests rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"This session has too many concurrent requests"}}`,
			want:   false,
		},
		{
			name:   "rate limit rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"Rate limit exceeded: 60 requests per minute"}}`,
			want:   false,
		},
		{
			name:   "quota rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"Session quota exceeded"}}`,
			want:   false,
		},
		{
			name:   "tool call limit rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"当前会话已达到最大工具调用次数"}}`,
			want:   false,
		},
		{
			name:   "session not found rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"Session not found"}}`,
			want:   false,
		},
		{
			name:   "invalid session uuid rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"Invalid session: session_id must be a valid UUID"}}`,
			want:   false,
		},
		{
			name:   "excluded param rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"param":"messages","message":"This session exceeded max messages"}}`,
			want:   false,
		},
		{
			name:   "excluded code rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"code":"previous_response_not_found","message":"session turn limit reached"}}`,
			want:   false,
		},
		{
			name:   "excluded type server_error rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"type":"server_error","message":"session turn limit reached"}}`,
			want:   false,
		},
		{
			name:   "html page rejected",
			status: http.StatusBadRequest,
			body:   `<html><body>session turn limit reached</body></html>`,
			want:   false,
		},
		{
			name:   "session idle timeout rejected",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"Session idle timeout reached"}}`,
			want:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsCodexSessionTurnLimitError(tc.status, []byte(tc.body)); got != tc.want {
				t.Fatalf("IsCodexSessionTurnLimitError(%d, %s) = %t, want %t", tc.status, tc.body, got, tc.want)
			}
		})
	}
}

func TestCodexSessionRotatorCASAndTTLAndBound(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	seq := 0
	rotator := NewCodexSessionRotator(time.Hour, 2, func() time.Time { return now }, func() string {
		seq++
		return fmt.Sprintf("rot-%d", seq)
	})

	id1, fresh1 := rotator.Rotate("scope-a", "hdr:x-session-id:s1", "s1", 0)
	if !fresh1 || id1 != "rot-1" {
		t.Fatalf("first rotate = (%q, %t), want (rot-1, true)", id1, fresh1)
	}
	// Concurrent failure carrying stale s1 must converge on rot-1.
	id2, fresh2 := rotator.Rotate("scope-a", "hdr:x-session-id:s1", "s1", 0)
	if fresh2 || id2 != "rot-1" {
		t.Fatalf("stale rotate = (%q, %t), want (rot-1, false)", id2, fresh2)
	}
	// Advancing clock by 30m and looking up refreshes TTL.
	now = now.Add(30 * time.Minute)
	if got, ok := rotator.Lookup("scope-a", "hdr:x-session-id:s1"); !ok || got != "rot-1" {
		t.Fatalf("lookup = (%q, %t), want (rot-1, true)", got, ok)
	}
	// Another 45m (75m total, 45m since refresh) must still be valid.
	now = now.Add(45 * time.Minute)
	// Failing with current rot-1 rotates to rot-2.
	id3, fresh3 := rotator.Rotate("scope-a", "hdr:x-session-id:s1", "rot-1", 0)
	if !fresh3 || id3 != "rot-2" {
		t.Fatalf("second rotate = (%q, %t), want (rot-2, true)", id3, fresh3)
	}

	// Bound eviction: insert s2 and s3 with maxEntries=2; s1 (oldest) is evicted.
	now = now.Add(time.Minute)
	rotator.Rotate("scope-a", "hdr:x-session-id:s2", "s2", 0)
	now = now.Add(time.Minute)
	rotator.Rotate("scope-a", "hdr:x-session-id:s3", "s3", 0)
	if _, ok := rotator.Lookup("scope-a", "hdr:x-session-id:s1"); ok {
		t.Fatal("expected oldest entry s1 to be evicted at maxEntries")
	}
	if _, ok := rotator.Lookup("scope-a", "hdr:x-session-id:s2"); !ok {
		t.Fatal("expected s2 to remain cached")
	}

	// After TTL, entries expire.
	now = now.Add(2 * time.Hour)
	if _, ok := rotator.Lookup("scope-a", "hdr:x-session-id:s2"); ok {
		t.Fatal("expected s2 to expire after TTL")
	}
}

func TestCodexSessionRotatorAcquireProactiveRotation(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	seq := 0
	rotator := NewCodexSessionRotator(time.Hour, 8, func() time.Time { return now }, func() string {
		seq++
		return fmt.Sprintf("pro-%d", seq)
	})

	// maxTurns=0 must not allocate counter entries for unrotated sessions.
	if got, ok := rotator.Acquire("scope-a", "hdr:x-session-id:smart", 0); ok || got != "" {
		t.Fatalf("maxTurns=0 Acquire = (%q, %t), want empty/false", got, ok)
	}
	if len(rotator.entries) != 0 {
		t.Fatalf("expected no entry allocated when maxTurns=0, got %d", len(rotator.entries))
	}

	// Acquire does not increment; only RecordSuccess increments count.
	for i := 1; i <= 3; i++ {
		if got, ok := rotator.Acquire("scope-a", "hdr:x-session-id:s1", 3); ok || got != "" {
			t.Fatalf("req %d Acquire = (%q, %t), want unrotated", i, got, ok)
		}
		rotator.RecordSuccess("scope-a", "hdr:x-session-id:s1", "")
	}
	// After 3 successes, next Acquire proactively rotates to pro-1 (count=0).
	if got, ok := rotator.Acquire("scope-a", "hdr:x-session-id:s1", 3); !ok || got != "pro-1" {
		t.Fatalf("req 4 Acquire = (%q, %t), want (pro-1, true)", got, ok)
	}
	// Failed attempt (no RecordSuccess) must not advance pro-1's count.
	if got, ok := rotator.Acquire("scope-a", "hdr:x-session-id:s1", 3); !ok || got != "pro-1" {
		t.Fatalf("retry Acquire = (%q, %t), want (pro-1, true)", got, ok)
	}
	// Stale late success for original session ("") must not pollute pro-1's count.
	rotator.RecordSuccess("scope-a", "hdr:x-session-id:s1", "")
	for i := 1; i <= 3; i++ {
		if got, ok := rotator.Acquire("scope-a", "hdr:x-session-id:s1", 3); !ok || got != "pro-1" {
			t.Fatalf("pro-1 req %d Acquire = (%q, %t), want (pro-1, true)", i, got, ok)
		}
		rotator.RecordSuccess("scope-a", "hdr:x-session-id:s1", "pro-1")
	}
	if got, ok := rotator.Acquire("scope-a", "hdr:x-session-id:s1", 3); !ok || got != "pro-2" {
		t.Fatalf("after 3 successes Acquire = (%q, %t), want (pro-2, true)", got, ok)
	}

	// Fallback Rotate resets count to 0; stale CAS does not increment until RecordSuccess.
	id, fresh := rotator.Rotate("scope-a", "hdr:x-session-id:s1", "pro-2", 3)
	if !fresh || id != "pro-3" {
		t.Fatalf("fallback Rotate = (%q, %t), want (pro-3, true)", id, fresh)
	}
	if got, freshCAS := rotator.Rotate("scope-a", "hdr:x-session-id:s1", "pro-2", 3); freshCAS || got != "pro-3" {
		t.Fatalf("stale CAS Rotate = (%q, %t), want (pro-3, false)", got, freshCAS)
	}
	for i := 1; i <= 3; i++ {
		if got, ok := rotator.Acquire("scope-a", "hdr:x-session-id:s1", 3); !ok || got != "pro-3" {
			t.Fatalf("pro-3 req %d Acquire = (%q, %t), want (pro-3, true)", i, got, ok)
		}
		rotator.RecordSuccess("scope-a", "hdr:x-session-id:s1", "pro-3")
	}
	if got, ok := rotator.Acquire("scope-a", "hdr:x-session-id:s1", 3); !ok || got != "pro-4" {
		t.Fatalf("threshold Acquire = (%q, %t), want (pro-4, true)", got, ok)
	}
}

func TestCodexSessionRotationHeadersAndBody(t *testing.T) {
	headers := http.Header{
		"x-session-id":          []string{"zcode-orig"},
		"session_id":            []string{"legacy-orig"},
		"Session-Id":            []string{"derived-orig"},
		"Thread-Id":             []string{"derived-orig"},
		"X-Codex-Window-Id":     []string{"derived-orig"},
		"X-Client-Request-Id":   []string{"req-unique-99"},
		"X-Codex-Turn-Metadata": []string{`{"session_id":"meta-orig","prompt_cache_key":"derived-orig","other":"keep"}`},
	}
	doc := ojson.NewDocString(`{"model":"gpt-5.4","prompt_cache_key":"derived-orig","client_metadata":{"session_id":"derived-orig","keep":1}}`)

	origin := ExtractCodexSessionRotationOrigin(headers, doc, "ctx-orig")
	if origin.Key != "hdr:x-session-id:zcode-orig" {
		t.Fatalf("origin.Key = %q, want hdr:x-session-id:zcode-orig", origin.Key)
	}
	if !ApplyCodexSessionRotationBodyDoc(doc, origin, "new-uuid") {
		t.Fatal("expected body mutation")
	}
	if got := doc.Get("prompt_cache_key").String(); got != "new-uuid" {
		t.Fatalf("prompt_cache_key = %q, want new-uuid", got)
	}
	if got := doc.Get("client_metadata.session_id").String(); got != "new-uuid" {
		t.Fatalf("client_metadata.session_id = %q, want new-uuid", got)
	}
	if got := doc.Get("client_metadata.keep").Int(); got != 1 {
		t.Fatalf("client_metadata.keep = %d, want 1", got)
	}

	if !ApplyCodexSessionRotationHeaders(headers, origin, "new-uuid") {
		t.Fatal("expected header mutation")
	}
	if got := headers["x-session-id"]; len(got) != 1 || got[0] != "new-uuid" {
		t.Fatalf("x-session-id casing/value = %v", got)
	}
	if got := headers["session_id"]; len(got) != 1 || got[0] != "new-uuid" {
		t.Fatalf("session_id casing/value = %v", got)
	}
	if got := headers.Get("X-Client-Request-Id"); got != "req-unique-99" {
		t.Fatalf("unrelated X-Client-Request-Id was overwritten: %q", got)
	}
	meta := headers.Get("X-Codex-Turn-Metadata")
	if ojson.Get(meta, "session_id").String() != "new-uuid" || ojson.Get(meta, "prompt_cache_key").String() != "new-uuid" || ojson.Get(meta, "other").String() != "keep" {
		t.Fatalf("unexpected X-Codex-Turn-Metadata = %s", meta)
	}
}
