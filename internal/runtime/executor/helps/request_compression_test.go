package helps

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func largeJSONPayload(size int) []byte {
	var b strings.Builder
	b.WriteString(`{"model":"gpt-5","messages":[{"role":"user","content":"`)
	chunk := "repeated agent context block for compression ratio test 0123456789 "
	for b.Len() < size {
		b.WriteString(chunk)
	}
	b.WriteString(`"}]}`)
	return []byte(b.String())
}

func decodeIncomingRequestBody(t *testing.T, r *http.Request) ([]byte, string, error) {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, "", err
	}
	enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
	switch enc {
	case "", "identity":
		return raw, "", nil
	case "zstd":
		dec, errNew := zstd.NewReader(bytes.NewReader(raw))
		if errNew != nil {
			return nil, enc, errNew
		}
		defer dec.Close()
		out, errRead := io.ReadAll(dec)
		return out, enc, errRead
	case "gzip":
		gr, errNew := gzip.NewReader(bytes.NewReader(raw))
		if errNew != nil {
			return nil, enc, errNew
		}
		defer func() { _ = gr.Close() }()
		out, errRead := io.ReadAll(gr)
		return out, enc, errRead
	default:
		return raw, enc, errors.New("unsupported encoding: " + enc)
	}
}

func newCompressionTestReporter(mode string) *UsageReporter {
	auth := &cliproxyauth.Auth{
		ID:       "test-auth",
		Provider: "openai-compatibility",
		Attributes: map[string]string{
			cliproxyauth.AttributeRequestCompression: mode,
		},
	}
	return NewUsageReporter(context.Background(), "openai-compatibility", "gpt-5", auth)
}

func postJSON(t *testing.T, client *http.Client, targetURL string, payload []byte) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("client.Do: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll response: %v", err)
	}
	return resp, string(body)
}

func TestRequestCompressionAutoProbesZstdAndLatches(t *testing.T) {
	ResetRequestCompressionCache()
	t.Cleanup(ResetRequestCompressionCache)

	payload := largeJSONPayload(4096)
	var seenEncodings []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decoded, enc, err := decodeIncomingRequestBody(t, r)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		seenEncodings = append(seenEncodings, enc)
		if !bytes.Equal(decoded, payload) {
			t.Errorf("decoded payload mismatch")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	// Request 1: probes zstd and latches.
	r1 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	c1 := r1.TrackHTTPClient(srv.Client())
	resp1, _ := postJSON(t, c1, srv.URL+"/v1/chat/completions", payload)
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("status1 = %d, want 200", resp1.StatusCode)
	}
	tb1 := r1.buildTimingBreakdown(time.Now(), 0, false)
	if tb1 == nil || tb1.RequestCompression != "zstd" {
		t.Fatalf("tb1 = %+v, want RequestCompression=zstd", tb1)
	}
	if tb1.RequestUncompressedBytes != int64(len(payload)) || tb1.RequestBytes <= 0 || tb1.RequestBytes >= tb1.RequestUncompressedBytes {
		t.Fatalf("tb1 bytes = wire:%d raw:%d, want 0 < wire < raw(%d)", tb1.RequestBytes, tb1.RequestUncompressedBytes, len(payload))
	}
	if tb1.RoundTrips != 1 {
		t.Fatalf("tb1.RoundTrips = %d, want 1", tb1.RoundTrips)
	}

	// Request 2: uses cached zstd directly in one round-trip.
	r2 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	c2 := r2.TrackHTTPClient(srv.Client())
	resp2, _ := postJSON(t, c2, srv.URL+"/v1/chat/completions", payload)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("status2 = %d, want 200", resp2.StatusCode)
	}
	tb2 := r2.buildTimingBreakdown(time.Now(), 0, false)
	if tb2 == nil || tb2.RequestCompression != "zstd" || tb2.RoundTrips != 1 {
		t.Fatalf("tb2 = %+v, want zstd with 1 round-trip", tb2)
	}
	if len(seenEncodings) != 2 || seenEncodings[0] != "zstd" || seenEncodings[1] != "zstd" {
		t.Fatalf("seenEncodings = %v, want [zstd zstd]", seenEncodings)
	}
}

func TestRequestCompressionAutoFallsBackToGzipAndLatches(t *testing.T) {
	ResetRequestCompressionCache()
	t.Cleanup(ResetRequestCompressionCache)

	payload := largeJSONPayload(4096)
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
		seen = append(seen, enc)
		if enc == "zstd" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			_, _ = w.Write([]byte(`{"error":"zstd not supported"}`))
			return
		}
		decoded, _, err := decodeIncomingRequestBody(t, r)
		if err != nil || !bytes.Equal(decoded, payload) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	// Request 1: zstd (415) -> gzip (200) and latches gzip.
	r1 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	resp1, _ := postJSON(t, r1.TrackHTTPClient(srv.Client()), srv.URL+"/v1/messages", payload)
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("status1 = %d, want 200", resp1.StatusCode)
	}
	tb1 := r1.buildTimingBreakdown(time.Now(), 0, false)
	if tb1 == nil || tb1.RequestCompression != "gzip" || tb1.RoundTrips != 2 {
		t.Fatalf("tb1 = %+v, want gzip with 2 round-trips", tb1)
	}

	// Request 2: skips zstd and sends gzip directly.
	r2 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	resp2, _ := postJSON(t, r2.TrackHTTPClient(srv.Client()), srv.URL+"/v1/messages", payload)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("status2 = %d, want 200", resp2.StatusCode)
	}
	tb2 := r2.buildTimingBreakdown(time.Now(), 0, false)
	if tb2 == nil || tb2.RequestCompression != "gzip" || tb2.RoundTrips != 1 {
		t.Fatalf("tb2 = %+v, want gzip with 1 round-trip", tb2)
	}
	if strings.Join(seen, ",") != "zstd,gzip,gzip" {
		t.Fatalf("seen = %v, want [zstd gzip gzip]", seen)
	}
}

func TestRequestCompressionAutoFallsBackToPlainAndLatchesNone(t *testing.T) {
	ResetRequestCompressionCache()
	t.Cleanup(ResetRequestCompressionCache)

	payload := largeJSONPayload(4096)
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
		seen = append(seen, enc)
		if enc != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"unsupported content encoding"}`))
			return
		}
		raw, _ := io.ReadAll(r.Body)
		if !bytes.Equal(raw, payload) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	// Request 1: zstd -> gzip -> plain (200), latches none.
	r1 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	resp1, _ := postJSON(t, r1.TrackHTTPClient(srv.Client()), srv.URL+"/v1/chat/completions", payload)
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("status1 = %d, want 200", resp1.StatusCode)
	}
	tb1 := r1.buildTimingBreakdown(time.Now(), 0, false)
	if tb1 == nil || tb1.RequestCompression != "" || tb1.RequestUncompressedBytes != 0 || tb1.RoundTrips != 3 {
		t.Fatalf("tb1 = %+v, want uncompressed with 3 round-trips", tb1)
	}

	// Request 2: sends plaintext directly in 1 round-trip.
	r2 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	resp2, _ := postJSON(t, r2.TrackHTTPClient(srv.Client()), srv.URL+"/v1/chat/completions", payload)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("status2 = %d, want 200", resp2.StatusCode)
	}
	tb2 := r2.buildTimingBreakdown(time.Now(), 0, false)
	if tb2 == nil || tb2.RequestCompression != "" || tb2.RoundTrips != 1 {
		t.Fatalf("tb2 = %+v, want uncompressed with 1 round-trip", tb2)
	}
	if strings.Join(seen, ",") != "zstd,gzip,," {
		t.Fatalf("seen = %v, want [zstd gzip '' '']", seen)
	}
}

func TestRequestCompressionAutoDoesNotPoisonCacheOnBusinessError(t *testing.T) {
	ResetRequestCompressionCache()
	t.Cleanup(ResetRequestCompressionCache)

	payload := largeJSONPayload(4096)
	var rejectAll atomic.Bool
	rejectAll.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rejectAll.Load() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"context length exceeded"}}`))
			return
		}
		decoded, _, err := decodeIncomingRequestBody(t, r)
		if err != nil || !bytes.Equal(decoded, payload) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	// Request 1: a business error must not trigger a retry or latch "none".
	r1 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	resp1, body1 := postJSON(t, r1.TrackHTTPClient(srv.Client()), srv.URL+"/v1/chat/completions", payload)
	if resp1.StatusCode != http.StatusBadRequest || !strings.Contains(body1, "context length exceeded") {
		t.Fatalf("resp1 = %d %q, want 400 business error", resp1.StatusCode, body1)
	}
	if tb := r1.buildTimingBreakdown(time.Now(), 0, false); tb.RoundTrips != 1 || tb.RequestCompression != "zstd" {
		t.Fatalf("first request = %+v, want one zstd trip", tb)
	}

	// Request 2: now succeeds -> probes zstd fresh and latches zstd!
	rejectAll.Store(false)
	r2 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	resp2, _ := postJSON(t, r2.TrackHTTPClient(srv.Client()), srv.URL+"/v1/chat/completions", payload)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("resp2 status = %d, want 200", resp2.StatusCode)
	}
	tb2 := r2.buildTimingBreakdown(time.Now(), 0, false)
	if tb2 == nil || tb2.RequestCompression != "zstd" || tb2.RoundTrips != 1 {
		t.Fatalf("tb2 = %+v, want zstd with 1 round-trip", tb2)
	}
}

func TestRequestCompressionAutoSkipsFallbackOnAuthQuotaAndRedirect(t *testing.T) {
	ResetRequestCompressionCache()
	t.Cleanup(ResetRequestCompressionCache)

	payload := largeJSONPayload(4096)
	for _, status := range []int{http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusTemporaryRedirect} {
		var calls atomic.Int32
		rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls.Add(1)
			return &http.Response{
				StatusCode: status,
				Header:     http.Header{"Location": []string{"https://example.com/other"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":"stop"}`)),
			}, nil
		})
		r := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
		client := r.TrackHTTPClient(&http.Client{
			Transport: rt,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		})
		resp, _ := postJSON(t, client, "https://example.test/v1/chat/completions", payload)
		if resp.StatusCode != status {
			t.Fatalf("status=%d, want %d", resp.StatusCode, status)
		}
		if calls.Load() != 1 {
			t.Fatalf("status %d triggered %d calls, want 1", status, calls.Load())
		}
	}
}

func TestRequestCompressionAutoSkipsFallbackOnPreConnectDialError(t *testing.T) {
	ResetRequestCompressionCache()
	t.Cleanup(ResetRequestCompressionCache)

	payload := largeJSONPayload(4096)
	var calls atomic.Int32
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	})
	r := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	client := r.TrackHTTPClient(&http.Client{Transport: rt})
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://unreachable.test/v1/chat/completions", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	if _, err := client.Do(req); err == nil {
		t.Fatal("expected dial error")
	}
	if calls.Load() != 1 {
		t.Fatalf("dial error triggered %d calls, want 1", calls.Load())
	}
}

func TestRequestCompressionAutoCachedBoundaryFallbackAndJSON400Preservation(t *testing.T) {
	ResetRequestCompressionCache()
	t.Cleanup(ResetRequestCompressionCache)

	smallPayload := largeJSONPayload(2048)
	bigPayload := largeJSONPayload(8192)

	var mode atomic.Int32 // 0=ok, 1=json400 business error, 2=non-json 403 on compressed
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
		switch mode.Load() {
		case 0:
			decoded, _, err := decodeIncomingRequestBody(t, r)
			if err != nil || len(decoded) == 0 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case 1:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"max_tokens too large"}}`))
		case 2:
			if enc != "" {
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`<html><body>WAF blocked compressed upload</body></html>`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()

	// 1. Latch zstd.
	r1 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	postJSON(t, r1.TrackHTTPClient(srv.Client()), srv.URL+"/v1/chat/completions", smallPayload)
	if calls.Load() != 1 {
		t.Fatalf("calls after latch = %d, want 1", calls.Load())
	}

	// 2. Normal JSON 400 business error must NOT retry or downgrade cache.
	mode.Store(1)
	r2 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	resp2, body2 := postJSON(t, r2.TrackHTTPClient(srv.Client()), srv.URL+"/v1/chat/completions", bigPayload)
	if resp2.StatusCode != http.StatusBadRequest || !strings.Contains(body2, "max_tokens too large") {
		t.Fatalf("resp2 = %d %q", resp2.StatusCode, body2)
	}
	if calls.Load() != 2 {
		t.Fatalf("JSON 400 business error caused extra retry: calls=%d, want 2", calls.Load())
	}
	if tb2 := r2.buildTimingBreakdown(time.Now(), 0, false); tb2 == nil || tb2.RequestCompression != "zstd" {
		t.Fatalf("tb2 = %+v, want zstd retained on business error", tb2)
	}

	// 3. Non-JSON 403 WAF rejection falls back to plaintext and downgrades cache to none.
	mode.Store(2)
	r3 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	resp3, _ := postJSON(t, r3.TrackHTTPClient(srv.Client()), srv.URL+"/v1/chat/completions", bigPayload)
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("resp3 status = %d, want 200 after plaintext fallback", resp3.StatusCode)
	}
	tb3 := r3.buildTimingBreakdown(time.Now(), 0, false)
	if tb3 == nil || tb3.RequestCompression != "" || tb3.RoundTrips != 2 {
		t.Fatalf("tb3 = %+v, want uncompressed with 2 round-trips", tb3)
	}

	// 4. Subsequent request goes directly as plaintext in 1 round-trip.
	before := calls.Load()
	r4 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	resp4, _ := postJSON(t, r4.TrackHTTPClient(srv.Client()), srv.URL+"/v1/chat/completions", bigPayload)
	if resp4.StatusCode != http.StatusOK || calls.Load()-before != 1 {
		t.Fatalf("resp4 status=%d deltaCalls=%d, want 200 and 1 call", resp4.StatusCode, calls.Load()-before)
	}
}

func TestRequestCompressionEndpointCacheIsolationAndPathNormalization(t *testing.T) {
	ResetRequestCompressionCache()
	t.Cleanup(ResetRequestCompressionCache)

	payload := largeJSONPayload(4096)
	var seenPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
		seenPaths = append(seenPaths, r.URL.Path+":"+enc)
		switch r.URL.Path {
		case "/v1/chat/completions":
			if enc != "zstd" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusOK)
		case "/v1/messages":
			if enc == "zstd" {
				w.WriteHeader(http.StatusUnsupportedMediaType)
				return
			}
			w.WriteHeader(http.StatusOK)
		default:
			if enc == "zstd" {
				w.WriteHeader(http.StatusUnsupportedMediaType)
				return
			}
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	// Same host, different paths: /v1/chat/completions -> zstd, /v1/messages -> gzip.
	rChat := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	postJSON(t, rChat.TrackHTTPClient(srv.Client()), srv.URL+"/v1/chat/completions", payload)
	rClaude := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	postJSON(t, rClaude.TrackHTTPClient(srv.Client()), srv.URL+"/v1/messages", payload)

	if tb := rChat.buildTimingBreakdown(time.Now(), 0, false); tb.RequestCompression != "zstd" {
		t.Fatalf("chat compression = %q, want zstd", tb.RequestCompression)
	}
	if tb := rClaude.buildTimingBreakdown(time.Now(), 0, false); tb.RequestCompression != "gzip" {
		t.Fatalf("messages compression = %q, want gzip", tb.RequestCompression)
	}

	// Gemini sibling models share the normalized /models/*:streamGenerateContent cache key.
	rGem1 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	postJSON(t, rGem1.TrackHTTPClient(srv.Client()), srv.URL+"/v1beta/models/gemini-2.5-pro:streamGenerateContent", payload)
	rGem2 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	postJSON(t, rGem2.TrackHTTPClient(srv.Client()), srv.URL+"/v1beta/models/gemini-2.5-flash:streamGenerateContent", payload)

	if tb := rGem2.buildTimingBreakdown(time.Now(), 0, false); tb.RequestCompression != "gzip" || tb.RoundTrips != 1 {
		t.Fatalf("sibling gemini model tb = %+v, want cached gzip in 1 round-trip", tb)
	}
}

func TestRequestCompressionCacheTTLExpiry(t *testing.T) {
	ResetRequestCompressionCache()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	defaultRequestCompressionCache.setClock(func() time.Time { return now })
	t.Cleanup(func() {
		defaultRequestCompressionCache.setClock(nil)
		ResetRequestCompressionCache()
	})

	payload := largeJSONPayload(4096)
	var allowZstd atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
		if enc == "zstd" && !allowZstd.Load() {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		if enc == "gzip" && !allowZstd.Load() {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Initially unsupported -> latches none.
	r1 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	postJSON(t, r1.TrackHTTPClient(srv.Client()), srv.URL+"/v1/chat/completions", payload)
	if tb := r1.buildTimingBreakdown(now, 0, false); tb.RequestCompression != "" {
		t.Fatalf("tb1 compression = %q, want empty", tb.RequestCompression)
	}

	// Upstream upgrades to support zstd; within TTL, cache still serves none.
	allowZstd.Store(true)
	now = now.Add(12 * time.Hour)
	r2 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	postJSON(t, r2.TrackHTTPClient(srv.Client()), srv.URL+"/v1/chat/completions", payload)
	if tb := r2.buildTimingBreakdown(now, 0, false); tb.RequestCompression != "" || tb.RoundTrips != 1 {
		t.Fatalf("within TTL tb2 = %+v, want cached none", tb)
	}

	// Past 24h TTL -> cache expires, fresh probe discovers zstd!
	now = now.Add(13 * time.Hour)
	r3 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	postJSON(t, r3.TrackHTTPClient(srv.Client()), srv.URL+"/v1/chat/completions", payload)
	if tb := r3.buildTimingBreakdown(now, 0, false); tb.RequestCompression != "zstd" || tb.RoundTrips != 1 {
		t.Fatalf("after TTL tb3 = %+v, want re-probed zstd", tb)
	}
}

func TestRequestCompressionForcedModesAndEligibility(t *testing.T) {
	ResetRequestCompressionCache()
	t.Cleanup(ResetRequestCompressionCache)

	payload := largeJSONPayload(4096)
	smallPayload := []byte(`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}]}`)

	var lastEncoding string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastEncoding = strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Forced gzip.
	rGzip := newCompressionTestReporter(cliproxyauth.RequestCompressionGzip)
	postJSON(t, rGzip.TrackHTTPClient(srv.Client()), srv.URL+"/v1/chat/completions", payload)
	if lastEncoding != "gzip" {
		t.Fatalf("forced gzip sent %q, want gzip", lastEncoding)
	}
	if tb := rGzip.buildTimingBreakdown(time.Now(), 0, false); tb.RequestCompression != "gzip" || tb.RequestUncompressedBytes != int64(len(payload)) {
		t.Fatalf("forced gzip tb = %+v", tb)
	}

	// Disabled none.
	rNone := newCompressionTestReporter(cliproxyauth.RequestCompressionNone)
	postJSON(t, rNone.TrackHTTPClient(srv.Client()), srv.URL+"/v1/chat/completions", payload)
	if lastEncoding != "" {
		t.Fatalf("mode none sent %q, want empty", lastEncoding)
	}

	// Small payload (< 1 KiB) skipped even when forced zstd.
	rSmall := newCompressionTestReporter(cliproxyauth.RequestCompressionZstd)
	postJSON(t, rSmall.TrackHTTPClient(srv.Client()), srv.URL+"/v1/chat/completions", smallPayload)
	if lastEncoding != "" {
		t.Fatalf("small payload sent %q, want empty", lastEncoding)
	}

	// Non-JSON Content-Type (e.g. Connect-RPC protobuf / multipart) skipped.
	rProto := newCompressionTestReporter(cliproxyauth.RequestCompressionZstd)
	reqProto, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/connect", bytes.NewReader(payload))
	reqProto.Header.Set("Content-Type", "application/connect+proto")
	respProto, err := rProto.TrackHTTPClient(srv.Client()).Do(reqProto)
	if err != nil {
		t.Fatalf("proto Do: %v", err)
	}
	_ = respProto.Body.Close()
	if lastEncoding != "" {
		t.Fatalf("non-JSON content type sent %q, want empty", lastEncoding)
	}

	// Pre-compressed request (e.g. Codex OAuth) is observed without double-compressing.
	preCompressed, ok := compressRequestBody(payload, cliproxyauth.RequestCompressionZstd)
	if !ok {
		t.Fatal("compressRequestBody failed")
	}
	rPre := newCompressionTestReporter(cliproxyauth.RequestCompressionNone)
	rPre.SetRequestUncompressedBytes(int64(len(payload)))
	reqPre, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/backend-api/codex/responses", bytes.NewReader(preCompressed))
	reqPre.Header.Set("Content-Type", "application/json")
	reqPre.Header.Set("Content-Encoding", "zstd")
	respPre, err := rPre.TrackHTTPClient(srv.Client()).Do(reqPre)
	if err != nil {
		t.Fatalf("pre-compressed Do: %v", err)
	}
	_ = respPre.Body.Close()
	if tb := rPre.buildTimingBreakdown(time.Now(), 0, false); tb.RequestCompression != "zstd" || tb.RequestUncompressedBytes != int64(len(payload)) || tb.RequestBytes != int64(len(preCompressed)) {
		t.Fatalf("pre-compressed tb = %+v, want zstd raw=%d wire=%d", tb, len(payload), len(preCompressed))
	}
}

func TestCompressZstdWriterToRoundTripAndGates(t *testing.T) {
	payload := largeJSONPayload(64 << 10)
	compressed, ok, err := CompressZstdWriterTo(bytes.NewReader(payload), len(payload))
	if err != nil || !ok {
		t.Fatalf("CompressZstdWriterTo() = (len=%d, ok=%v, err=%v), want ok=true err=nil", len(compressed), ok, err)
	}
	if len(compressed) >= len(payload) {
		t.Fatalf("compressed len=%d >= raw len=%d", len(compressed), len(payload))
	}
	dec, errDec := zstd.NewReader(bytes.NewReader(compressed))
	if errDec != nil {
		t.Fatalf("zstd.NewReader: %v", errDec)
	}
	defer dec.Close()
	decoded, errRead := io.ReadAll(dec)
	if errRead != nil || !bytes.Equal(decoded, payload) {
		t.Fatalf("zstd decode mismatch: err=%v len=%d want=%d", errRead, len(decoded), len(payload))
	}

	// Nil writer, zero length, and incompressible tiny body should skip compression cleanly.
	if _, okNil, errNil := CompressZstdWriterTo(nil, 1024); okNil || errNil != nil {
		t.Fatalf("nil writer = (%v, %v), want (false, nil)", okNil, errNil)
	}
	if _, okZero, errZero := CompressZstdWriterTo(bytes.NewReader(payload), 0); okZero || errZero != nil {
		t.Fatalf("zero len = (%v, %v), want (false, nil)", okZero, errZero)
	}
	tiny := []byte(`{}`)
	if _, okTiny, errTiny := CompressZstdWriterTo(bytes.NewReader(tiny), len(tiny)); okTiny || errTiny != nil {
		t.Fatalf("incompressible tiny = (%v, %v), want (false, nil)", okTiny, errTiny)
	}
}
