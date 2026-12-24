package helps

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestRequestCompressionAutoDoesNotReplayAmbiguousFailures(t *testing.T) {
	const target = "https://images.test/v1/images/generations"
	payload := largeJSONPayload(4096)
	for _, tc := range []struct {
		name       string
		status     int
		body       string
		err        error
		invalidRaw bool
	}{
		{name: "eof-after-upload", err: io.EOF},
		{name: "reset-after-upload", err: io.ErrUnexpectedEOF},
		{name: "gateway", status: 502, body: "upstream disconnected"},
		{name: "empty", status: 400},
		{name: "invalid-json-raw-invalid", status: 400, body: `{"error":"invalid json"}`, invalidRaw: true},
		{name: "invalid-input", status: 400, body: `{"error":"failed to decode image"}`},
		{name: "bad-decode-detail", status: 400, body: `{"error":"failed to decode request body: invalid image"}`},
		{name: "header-mentioned", status: 400, body: `{"error":"missing field", "headers":{"content-encoding":"zstd"}}`},
		{name: "echoed-model", status: 400, body: `{"error":{"message":"Unknown model: unsupported-gzip"}}`},
		{name: "bad-attachment", status: 400, body: `{"error":"invalid gzip file in attachment"}`},
		{name: "unrelated-encoding", status: 400, body: `{"error":"unsupported content-encoding: br"}`},
		{name: "oversize", status: 400, body: "unsupported content encoding" + strings.Repeat(" ", requestCompressionPeekLimit)},
		{name: "forbidden", status: 403, body: "<html>access denied</html>"},
		{name: "missing-model", status: 404, body: `{"error":"no such model"}`},
		{name: "validation", status: 422, body: `{"error":"unknown field"}`},
	} {
		for _, cache := range []string{"cold", "warm"} {
			t.Run(cache+"/"+tc.name, func(t *testing.T) {
				ResetRequestCompressionCache()
				t.Cleanup(ResetRequestCompressionCache)
				wantEncoding := "zstd"
				if cache == "warm" {
					wantEncoding = "gzip"
					defaultRequestCompressionCache.lru.Set(target, requestCompressionCacheEntry{Encoding: wantEncoding, UpdatedAt: time.Now()})
				}
				reqPayload := payload
				if tc.invalidRaw {
					reqPayload = []byte(`{"broken": "` + strings.Repeat("a", 4096))
				}
				var calls int
				reporter := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
				client := reporter.TrackHTTPClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					calls++
					body, enc, errRead := decodeIncomingRequestBody(t, req)
					_ = req.Body.Close()
					if errRead != nil || enc != wantEncoding || !bytes.Equal(body, reqPayload) {
						t.Fatalf("upload %d: encoding=%q, err=%v", calls, enc, errRead)
					}
					if tc.err != nil {
						return nil, tc.err
					}
					return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
				})})
				req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, target, bytes.NewReader(reqPayload))
				req.Header.Set("Content-Type", "application/json")
				resp, err := client.Do(req)
				if !errors.Is(err, tc.err) {
					t.Fatalf("Do error = %v, want %v", err, tc.err)
				}
				if tc.err == nil {
					body, errRead := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					if errRead != nil || resp.StatusCode != tc.status || string(body) != tc.body {
						t.Fatalf("original response lost: %d %q, error=%v", resp.StatusCode, body, errRead)
					}
				}
				tb := reporter.buildTimingBreakdown(time.Now(), 0, false)
				if calls != 1 || tb.RoundTrips != 1 || tb.RequestCompression != wantEncoding {
					t.Fatalf("calls = %d, timing = %+v, want one %s upload", calls, tb, wantEncoding)
				}
				if entry, hit := defaultRequestCompressionCache.lru.Get(target); hit != (cache == "warm") || (hit && entry.Encoding != wantEncoding) {
					t.Fatalf("unexpected capability after failure: %+v, hit=%v", entry, hit)
				}
			})
		}
	}
}

func TestRequestCompressionOnlyRejectsTheAttemptedEncoding(t *testing.T) {
	const target = "https://images.test/v1/images/generations"
	ResetRequestCompressionCache()
	t.Cleanup(ResetRequestCompressionCache)
	const body = `{"error":{"message":"Unsupported Content-Encoding: zstd"}}`
	var seen []string
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		_ = req.Body.Close()
		seen = append(seen, req.Header.Get("Content-Encoding"))
		return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	auth := &cliproxyauth.Auth{Attributes: map[string]string{cliproxyauth.AttributeRequestCompression: "auto"}}
	_, got := postJSON(t, WithRequestCompression(client, auth), target, largeJSONPayload(4096))
	if !slices.Equal(seen, []string{"zstd", "gzip"}) || got != body {
		t.Fatalf("attempts = %q, body = %q; want only zstd and gzip", seen, got)
	}
}

func TestRequestCompressionClaudeEncodingErrorCodes(t *testing.T) {
	for _, code := range []string{"request_body_encoding_unsupported", "request_body_encoding_invalid", "invalid_request_error"} {
		body := []byte(`{"error":{"message":"Bad request","details":{"error_code":"` + code + `"}}}`)
		if got := looksLikeEncodingRejection(nil, body, "zstd"); got != (code != "invalid_request_error") {
			t.Errorf("encoding rejection for %q = %v", code, got)
		}
	}
}

func TestRequestCompressionPeekPreservesReadError(t *testing.T) {
	const partial = "unsupported content encoding"
	body := io.MultiReader(strings.NewReader(partial), iotest.ErrReader(io.ErrUnexpectedEOF))
	resp := &http.Response{StatusCode: 400, Body: io.NopCloser(body)}
	transport := requestCompressionTransport{mode: "auto"}
	if transport.encodingRejected(resp, "zstd", nil) != encodingRejectionNone {
		t.Fatal("partial error response must not permit replay")
	}
	got, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(got) != partial || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("partial body or read error lost: %q, %v", got, err)
	}
}

func TestRequestCompressionPeekTimesOnlyRetainedResponse(t *testing.T) {
	// The shared zstd encoder lazily creates its channel on first use. It must
	// belong to the process, not either of the two isolated synctest bubbles.
	payload := largeJSONPayload(4096)
	if _, ok := compressRequestBody(payload, cliproxyauth.RequestCompressionZstd); !ok {
		t.Fatal("expected a compressible request")
	}
	for _, mode := range []string{"packet-only", "normal"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ResetRequestCompressionCache()
				t.Cleanup(ResetRequestCompressionCache)
				client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					_ = req.Body.Close()
					switch req.Header.Get("Content-Encoding") {
					case "zstd":
						time.Sleep(10 * time.Millisecond)
						return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader("unsupported content-encoding"))}, nil
					case "gzip":
					default:
						t.Fatal("unexpected plaintext replay")
					}
					r, w := io.Pipe()
					go func() {
						time.Sleep(100 * time.Millisecond)
						_, _ = io.WriteString(w, `{"error":"`)
						time.Sleep(2 * time.Second)
						_, _ = io.WriteString(w, `bad input"}`)
						_ = w.Close()
					}()
					return &http.Response{StatusCode: 400, Body: r}, nil
				})}
				reporter := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
				tracked := reporter.trackHTTPClient(client, mode == "packet-only")
				_, body := postJSON(t, tracked, "https://example.test/messages", payload)
				if body != `{"error":"bad input"}` || reporter.ttftDuration() != 110*time.Millisecond || reporter.IsTTFTSet() != (mode == "normal") {
					t.Fatalf("response = %q, TTFT = %v, effective = %v", body, reporter.ttftDuration(), reporter.IsTTFTSet())
				}
			})
		})
	}
}

func TestRequestCompressionCachedNoneKeepsRequestBody(t *testing.T) {
	const target = "https://example.test/messages"
	defaultRequestCompressionCache.lru.Set(target, requestCompressionCacheEntry{Encoding: "none", UpdatedAt: time.Now()})
	t.Cleanup(ResetRequestCompressionCache)
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, target, bytes.NewReader(largeJSONPayload(4096)))
	req.Header.Set("Content-Type", "application/json")
	original := req.Body
	client := newCompressionTestReporter("auto").TrackHTTPClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		_ = req.Body.Close()
		if req.Body != original || req.Header.Get("Content-Encoding") != "" {
			t.Fatal("cached none must pass the original body to the transport")
		}
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})})
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
}

func TestRequestCompressionCacheWritesAreAsynchronousAndOrdered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newRequestCompressionCapabilityCache()
		var writes []string
		cache.persist = func(key string, entry requestCompressionCacheEntry) {
			if key != requestCompressionKVKey("endpoint") {
				t.Errorf("wrong KV key: %s", key)
			}
			time.Sleep(time.Second)
			writes = append(writes, entry.Encoding)
		}
		start := time.Now()
		cache.set("endpoint", "zstd")
		synctest.Wait()
		cache.lru.Delete("endpoint")
		if mode, hit := cache.get(t.Context(), "endpoint"); !hit || mode != "zstd" {
			t.Fatalf("lost in-flight capability after eviction: mode=%q, hit=%v", mode, hit)
		}
		cache.set("endpoint", "gzip")
		cache.set("endpoint", "none")
		cache.lru.Delete("endpoint")
		if mode, hit := cache.get(t.Context(), "endpoint"); !hit || mode != "none" || time.Since(start) != 0 {
			t.Fatalf("mode = %q, hit = %v, elapsed = %v; cache update waited for KV", mode, hit, time.Since(start))
		}
		// A KV read started before the downgrade and completed after eviction.
		old := requestCompressionCacheEntry{Encoding: "zstd", UpdatedAt: start}
		if mode, hit := cache.mergePersisted("endpoint", requestCompressionKVKey("endpoint"), old, true); !hit || mode != "none" {
			t.Fatalf("stale KV read overrode the pending downgrade: mode=%q, hit=%v", mode, hit)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if cached, hit := cache.lru.Get("endpoint"); hit && cached.Encoding != "none" {
			t.Fatalf("stale KV value persisted in memory after flush: %+v", cached)
		}
		if !slices.Equal(writes, []string{"zstd", "none"}) {
			t.Fatalf("persisted encodings = %v, want zstd and latest pending update", writes)
		}
	})
}

func TestWithRequestCompressionDoesNotModifySharedClient(t *testing.T) {
	payload := largeJSONPayload(4096)
	var seen []string
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body, enc, errRead := decodeIncomingRequestBody(t, req)
		_ = req.Body.Close()
		if errRead != nil || !bytes.Equal(body, payload) {
			t.Fatalf("unexpected payload: %v", errRead)
		}
		seen = append(seen, enc)
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})}
	auth := &cliproxyauth.Auth{Attributes: map[string]string{cliproxyauth.AttributeRequestCompression: "gzip"}}
	const target = "https://example.test/v1/messages/count_tokens"
	postJSON(t, WithRequestCompression(client, auth), target, payload)
	postJSON(t, client, target, payload)
	if !slices.Equal(seen, []string{"gzip", ""}) {
		t.Fatalf("encodings = %q, want [gzip, identity]", seen)
	}
}

func TestRequestCompressionAutoFallsBackOnJSONParseAndMalformedBodyErrors(t *testing.T) {
	payload := largeJSONPayload(4096)
	for _, tc := range []struct {
		name         string
		rejectZstd   string
		rejectGzip   string
		wantSeen     []string
		wantCached   string
		wantNextSeen string
	}{
		{
			name:         "fireworks-zstd-json-parse-error-falls-back-to-gzip",
			rejectZstd:   `{"error":{"message":"Unable to parse request body as JSON","param":null,"code":"BAD_REQUEST","type":"error"}}`,
			wantSeen:     []string{"zstd", "gzip"},
			wantCached:   "gzip",
			wantNextSeen: "gzip",
		},
		{
			name:         "invalid-json-falls-back-to-plaintext",
			rejectZstd:   `{"error":"invalid json"}`,
			rejectGzip:   `{"error":"invalid json"}`,
			wantSeen:     []string{"zstd", "gzip", ""},
			wantCached:   "none",
			wantNextSeen: "",
		},
		{
			name:         "fireworks-malformed-gzip-body-falls-back-to-plaintext",
			rejectZstd:   `{"error":{"message":"Unable to parse request body as JSON","code":"BAD_REQUEST","type":"error"}}`,
			rejectGzip:   `{"error":{"message":"Malformed gzip request body","code":"BAD_REQUEST","type":"error"}}`,
			wantSeen:     []string{"zstd", "gzip", ""},
			wantCached:   "none",
			wantNextSeen: "",
		},
		{
			name:         "go-json-parser-magic-byte-error",
			rejectZstd:   `{"error":{"message":"invalid character '(' looking for beginning of value"}}`,
			wantSeen:     []string{"zstd", "gzip"},
			wantCached:   "gzip",
			wantNextSeen: "gzip",
		},
		{
			name:         "parser-detail-error-after-colon",
			rejectZstd:   `{"error":"failed to parse request body: invalid utf-8"}`,
			wantSeen:     []string{"zstd", "gzip"},
			wantCached:   "gzip",
			wantNextSeen: "gzip",
		},
		{
			name:         "mismatched-encoding-name-does-not-skip-gzip-error",
			rejectZstd:   `{"error":{"message":"Malformed gzip request body"}}`,
			wantSeen:     []string{"zstd"},
			wantCached:   "",
			wantNextSeen: "zstd",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ResetRequestCompressionCache()
			t.Cleanup(ResetRequestCompressionCache)
			target := "https://example.test/v1/chat/completions/" + tc.name
			var seen []string
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				enc := req.Header.Get("Content-Encoding")
				seen = append(seen, enc)
				_ = req.Body.Close()
				if enc == "zstd" && tc.rejectZstd != "" {
					return &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(tc.rejectZstd))}, nil
				}
				if enc == "gzip" && tc.rejectGzip != "" {
					return &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(tc.rejectGzip))}, nil
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
			})}
			r1 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
			postJSON(t, r1.TrackHTTPClient(client), target, payload)
			if !slices.Equal(seen, tc.wantSeen) {
				t.Fatalf("first request attempts = %q, want %q", seen, tc.wantSeen)
			}
			entry, hit := defaultRequestCompressionCache.lru.Get(target)
			if tc.wantCached == "" {
				if hit {
					t.Fatalf("unexpected cached entry %+v", entry)
				}
			} else if !hit || entry.Encoding != tc.wantCached {
				t.Fatalf("cached entry = %+v (hit=%v), want %q", entry, hit, tc.wantCached)
			}
			seen = nil
			r2 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
			postJSON(t, r2.TrackHTTPClient(client), target, payload)
			if !slices.Equal(seen, []string{tc.wantNextSeen}) {
				t.Fatalf("second request attempts = %q, want [%q]", seen, tc.wantNextSeen)
			}
		})
	}
}

func TestRequestCompressionCachedZstdStepsDownToGzipAndUpdatesCache(t *testing.T) {
	ResetRequestCompressionCache()
	now := time.Date(2026, 12, 23, 16, 57, 37, 0, time.UTC)
	defaultRequestCompressionCache.setClock(func() time.Time { return now })
	t.Cleanup(func() {
		defaultRequestCompressionCache.setClock(nil)
		ResetRequestCompressionCache()
	})

	const target = "https://api.fireworks.ai/inference/v1/chat/completions"
	payload := largeJSONPayload(4096)
	var rejectZstd bool
	var seen []string
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		enc := req.Header.Get("Content-Encoding")
		seen = append(seen, enc)
		_ = req.Body.Close()
		if rejectZstd && enc == "zstd" {
			return &http.Response{
				StatusCode: http.StatusBadRequest,
				Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"Unable to parse request body as JSON","code":"BAD_REQUEST","type":"error"}}`)),
			}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	})}

	// Initially latch zstd.
	r1 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	resp1, _ := postJSON(t, r1.TrackHTTPClient(client), target, payload)
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("resp1 status = %d, want 200", resp1.StatusCode)
	}

	// Upstream starts rejecting zstd with a JSON parse 400: step down to gzip and refresh cache.
	rejectZstd = true
	seen = nil
	r2 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	resp2, _ := postJSON(t, r2.TrackHTTPClient(client), target, payload)
	if resp2.StatusCode != http.StatusOK || !slices.Equal(seen, []string{"zstd", "gzip"}) {
		t.Fatalf("resp2 status = %d, seen = %q; want 200 and [zstd gzip]", resp2.StatusCode, seen)
	}
	if entry, hit := defaultRequestCompressionCache.lru.Get(target); !hit || entry.Encoding != "gzip" {
		t.Fatalf("cache after step-down = %+v (hit=%v), want gzip", entry, hit)
	}

	// Next request uses gzip directly.
	seen = nil
	r3 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	resp3, _ := postJSON(t, r3.TrackHTTPClient(client), target, payload)
	if resp3.StatusCode != http.StatusOK || !slices.Equal(seen, []string{"gzip"}) {
		t.Fatalf("resp3 status = %d, seen = %q; want 200 and [gzip]", resp3.StatusCode, seen)
	}

	// After 24h TTL expiry, re-probe zstd -> Fireworks 400 -> cleanly re-latch gzip.
	now = now.Add(requestCompressionCacheTTL + time.Second)
	seen = nil
	r4 := newCompressionTestReporter(cliproxyauth.RequestCompressionAuto)
	resp4, _ := postJSON(t, r4.TrackHTTPClient(client), target, payload)
	if resp4.StatusCode != http.StatusOK || !slices.Equal(seen, []string{"zstd", "gzip"}) {
		t.Fatalf("resp4 after TTL status = %d, seen = %q; want 200 and [zstd gzip]", resp4.StatusCode, seen)
	}
	if entry, hit := defaultRequestCompressionCache.lru.Get(target); !hit || entry.Encoding != "gzip" {
		t.Fatalf("cache after TTL re-probe = %+v (hit=%v), want gzip", entry, hit)
	}
}
