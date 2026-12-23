package executor

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func readCompressedRequest(t *testing.T, req *http.Request) []byte {
	t.Helper()
	decoded, errDecode := helps.DecodeResponseBody(req.Body, req.Header)
	if errDecode != nil {
		t.Fatal(errDecode)
	}
	return readCodexCompressionBody(t, decoded)
}

func TestCountTokensCompressesFinalProviderPayload(t *testing.T) {
	cfg := &config.Config{Payload: config.PayloadConfig{Override: []config.PayloadRule{{
		Models: []config.PayloadModelRule{{Name: "*", Provider: "count-provider"}},
		Params: map[string]any{"audit.-1": "once"},
	}}}}
	text := strings.Repeat("count this text ", 200)
	gemini := []byte(`{"contents":[{"role":"user","parts":[{"text":"` + text + `"}]}]}`)
	claude := []byte(`{"messages":[{"role":"user","content":"` + text + `"}]}`)
	for _, tc := range []struct {
		exec    cliproxyauth.ProviderExecutor
		model   string
		format  sdktranslator.Format
		payload []byte
		root    string
	}{
		{NewClaudeExecutor(cfg), "claude-sonnet-4-5", sdktranslator.FormatClaude, claude, ""},
		{NewKimiExecutor(cfg), "kimi-k2.5", sdktranslator.FormatClaude, claude, ""},
		{NewGeminiExecutor(cfg), "gemini-3.7-flash", sdktranslator.FormatGemini, gemini, ""},
		{NewGeminiVertexExecutor(cfg), "gemini-3.7-flash", sdktranslator.FormatGemini, gemini, ""},
		{NewAntigravityExecutor(cfg), "gemini-3.6-flash-high", sdktranslator.FormatGemini, gemini, "request."},
	} {
		t.Run(tc.exec.Identifier(), func(t *testing.T) {
			auth := &cliproxyauth.Auth{Attributes: map[string]string{"api_key": "test"}}
			if tc.exec.Identifier() == "antigravity" {
				auth = testAntigravityAuth("https://example.invalid")
			}
			auth.Attributes["provider_name"] = "count-provider"
			auth.Attributes["service_tier"] = "standard_only"
			auth.Attributes[cliproxyauth.AttributeRequestCompression] = "gzip"
			var calls int
			transport := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				if got := req.Header.Get("Content-Encoding"); got != "gzip" {
					t.Errorf("Content-Encoding = %q, want gzip", got)
				}
				body := readCompressedRequest(t, req)
				if got := ojson.GetBytes(body, tc.root+"audit").Raw; got != `["once"]` {
					t.Errorf("provider rule audit = %s, want one application", got)
				}
				if tier := ojson.GetBytes(body, tc.root+"service_tier"); tier.Exists() {
					t.Errorf("count_tokens received credential service_tier %s", tier.Raw)
				}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"input_tokens":42,"totalTokens":42}`)), Request: req}, nil
			})
			ctx := context.WithValue(t.Context(), "cliproxy.roundtripper", transport)
			_, err := tc.exec.CountTokens(ctx, auth, cliproxyexecutor.Request{Model: tc.model, Payload: tc.payload}, cliproxyexecutor.Options{SourceFormat: tc.format})
			if err != nil || calls != 1 {
				t.Fatalf("CountTokens: calls=%d, err=%v", calls, err)
			}
		})
	}
}
