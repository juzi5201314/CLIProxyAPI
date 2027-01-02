package pluginwire

import (
	"bytes"
	"context"
	"sync"
	"testing"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestAcquireResponseTransformJSONMatchesMarshalParity(t *testing.T) {
	ctx := WithAttempt(context.Background())
	cases := []struct {
		name string
		req  pluginapi.ResponseTransformRequest
	}{
		{
			name: "stream_with_bodies",
			req: pluginapi.ResponseTransformRequest{
				FromFormat:        "codex",
				ToFormat:          "openai-response",
				Model:             `gpt-5.4"quote<tag>&test`,
				Stream:            true,
				OriginalRequest:   []byte(`{"model":"gpt-5.4","input":"hello"}`),
				TranslatedRequest: []byte(`{"model":"gpt-5.4","instructions":"sys"}`),
				Body:              []byte(`data: {"type":"response.output_text.delta","delta":"hi"}`),
			},
		},
		{
			name: "nil_slices",
			req: pluginapi.ResponseTransformRequest{
				FromFormat: "codex",
				ToFormat:   "openai-response",
				Model:      "gpt-5.4",
				Stream:     true,
			},
		},
		{
			name: "empty_non_nil_slices",
			req: pluginapi.ResponseTransformRequest{
				FromFormat:        "codex",
				ToFormat:          "openai-response",
				Model:             "gpt-5.4",
				Stream:            true,
				OriginalRequest:   []byte{},
				TranslatedRequest: []byte{},
				Body:              []byte{},
			},
		},
		{
			name: "non_stream_mixed_nil_and_body",
			req: pluginapi.ResponseTransformRequest{
				FromFormat:      "openai",
				ToFormat:        "claude",
				Model:           "claude-sonnet-4-6",
				Stream:          false,
				OriginalRequest: []byte(`{"a":1}`),
				Body:            []byte(`{"ok":true}`),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want, errWant := json.Marshal(tc.req)
			if errWant != nil {
				t.Fatalf("json.Marshal: %v", errWant)
			}
			got, release, errGot := AcquireResponseTransformJSON(
				ctx,
				tc.req.FromFormat,
				tc.req.ToFormat,
				tc.req.Model,
				tc.req.Stream,
				tc.req.OriginalRequest,
				tc.req.TranslatedRequest,
				tc.req.Body,
			)
			if errGot != nil {
				t.Fatalf("AcquireResponseTransformJSON: %v", errGot)
			}
			defer release()
			if !bytes.Equal(got, want) {
				t.Fatalf("AcquireResponseTransformJSON mismatch:\ngot:  %s\nwant: %s", got, want)
			}
		})
	}
}

func TestAcquireResponseTransformJSONCachesStreamPrefix(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := WithAttempt(parent)

	orig := bytes.Repeat([]byte("A"), 256<<10)
	trans := bytes.Repeat([]byte("B"), 256<<10)
	chunk := []byte(`data: {"type":"response.output_text.delta","delta":"hello"}`)

	// Warm up cached prefix on first chunk.
	first, releaseFirst, err := AcquireResponseTransformJSON(ctx, "codex", "openai-response", "gpt-5.4", true, orig, trans, chunk)
	if err != nil {
		t.Fatalf("warm AcquireResponseTransformJSON: %v", err)
	}
	wantFirst, _ := json.Marshal(pluginapi.ResponseTransformRequest{
		FromFormat:        "codex",
		ToFormat:          "openai-response",
		Model:             "gpt-5.4",
		Stream:            true,
		OriginalRequest:   orig,
		TranslatedRequest: trans,
		Body:              chunk,
	})
	if !bytes.Equal(first, wantFirst) {
		t.Fatal("warm payload mismatch")
	}
	releaseFirst()

	res := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			payload, release, errCall := AcquireResponseTransformJSON(ctx, "codex", "openai-response", "gpt-5.4", true, orig, trans, chunk)
			if errCall != nil || len(payload) != len(wantFirst) {
				b.Fatalf("unexpected result: len=%d err=%v", len(payload), errCall)
			}
			release()
		}
	})
	if res.AllocedBytesPerOp() > 1024 {
		t.Fatalf("cached stream chunk allocated %d B/op (%d allocs/op), want <= 1024 B/op", res.AllocedBytesPerOp(), res.AllocsPerOp())
	}
}

func TestAcquireResponseTransformJSONConcurrentAndCancelSafe(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := WithAttempt(parent)

	orig := bytes.Repeat([]byte("X"), 32<<10)
	trans := bytes.Repeat([]byte("Y"), 32<<10)

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			body := []byte(`data: {"chunk":1}`)
			for i := 0; i < 20; i++ {
				payload, release, err := AcquireResponseTransformJSON(ctx, "codex", "openai-response", "gpt-5.4", true, orig, trans, body)
				if err != nil {
					t.Errorf("goroutine %d err: %v", id, err)
					return
				}
				var decoded pluginapi.ResponseTransformRequest
				if errUnmarshal := json.Unmarshal(payload, &decoded); errUnmarshal != nil {
					t.Errorf("goroutine %d unmarshal: %v", id, errUnmarshal)
					release()
					return
				}
				if !bytes.Equal(decoded.Body, body) || len(decoded.OriginalRequest) != len(orig) {
					t.Errorf("goroutine %d corrupted decoded payload", id)
				}
				release()
				if id == 0 && i == 10 {
					cancel()
				}
			}
		}(g)
	}
	wg.Wait()
}
