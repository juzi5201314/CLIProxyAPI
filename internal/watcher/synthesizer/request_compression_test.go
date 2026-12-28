package synthesizer

import (
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestConfigSynthesizer_RequestCompressionDefaultsAndOverrides(t *testing.T) {
	cfg := &config.Config{
		GeminiKey: []config.GeminiKey{
			{APIKey: "gem-default"},
			{APIKey: "gem-none", RequestCompression: "none"},
		},
		InteractionsKey: []config.GeminiKey{
			{APIKey: "int-default"},
		},
		ClaudeKey: []config.ClaudeKey{
			{APIKey: "claude-default"},
			{APIKey: "claude-gzip", RequestCompression: "gzip"},
		},
		CodexKey: []config.CodexKey{
			{APIKey: "codex-default", BaseURL: "https://codex.example.com"},
		},
		XAIKey: []config.XAIKey{
			{APIKey: "xai-zstd", BaseURL: "https://xai.example.com", RequestCompression: "zstd"},
		},
		MetaKey: []config.MetaKey{
			{APIKey: "meta-default", BaseURL: "https://meta.example.com"},
		},
		OpenAICompatibility: []config.OpenAICompatibility{
			{
				Name:    "compat-default",
				BaseURL: "https://compat.example.com/v1",
				APIKeyEntries: []config.OpenAICompatibilityAPIKey{
					{APIKey: "compat-key"},
				},
			},
			{
				Name:               "compat-off",
				BaseURL:            "https://compat-off.example.com/v1",
				RequestCompression: "none",
			},
		},
		VertexCompatAPIKey: []config.VertexCompatKey{
			{APIKey: "vertex-default", BaseURL: "https://vertex.example.com"},
		},
	}

	auths, err := NewConfigSynthesizer().Synthesize(&SynthesisContext{
		Config:      cfg,
		Now:         time.Unix(1700000000, 0),
		IDGenerator: NewStableIDGenerator(),
	})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}

	gotByKey := make(map[string]string, len(auths))
	for _, a := range auths {
		k := a.Attributes["api_key"]
		if k == "" {
			k = a.Label
		}
		gotByKey[k] = a.RequestCompressionMode()
	}

	want := map[string]string{
		"gem-default":    coreauth.RequestCompressionAuto,
		"gem-none":       coreauth.RequestCompressionNone,
		"int-default":    coreauth.RequestCompressionAuto,
		"claude-default": coreauth.RequestCompressionAuto,
		"claude-gzip":    coreauth.RequestCompressionGzip,
		"codex-default":  coreauth.RequestCompressionAuto,
		"xai-zstd":       coreauth.RequestCompressionZstd,
		"meta-default":   coreauth.RequestCompressionAuto,
		"compat-key":     coreauth.RequestCompressionAuto,
		"compat-off":     coreauth.RequestCompressionNone,
		"vertex-default": coreauth.RequestCompressionAuto,
	}
	for k, wantMode := range want {
		if got := gotByKey[k]; got != wantMode {
			t.Errorf("auth[%q].RequestCompressionMode() = %q, want %q", k, got, wantMode)
		}
	}
}

func TestClaudeCredentialCompressionTakesPrecedenceOverProvider(t *testing.T) {
	cfg := &config.Config{ClaudeKey: []config.ClaudeKey{
		{APIKey: "default"}, {APIKey: "auto", RequestCompression: "auto"}, {APIKey: "none", RequestCompression: "none"},
	}}
	cfg.Claude.UpstreamRequestCompression = true
	auths, err := NewConfigSynthesizer().Synthesize(&SynthesisContext{Config: cfg, IDGenerator: NewStableIDGenerator()})
	if err != nil || len(auths) != 3 {
		t.Fatalf("Synthesize: count=%d error=%v", len(auths), err)
	}
	for i, want := range []string{"", "auto", "none"} {
		if got := auths[i].RequestCompressionMode(); got != want {
			t.Errorf("key %d: compression = %q, want %q", i, got, want)
		}
	}
}

func TestSynthesizeAuthFile_RequestCompressionMetadata(t *testing.T) {
	ctx := &SynthesisContext{Now: time.Unix(1700000000, 0)}

	// Unset OAuth credential leaves request_compression empty (disabled by default).
	authsDefault, err := SynthesizeAuthFile(ctx, "claude-default.json", []byte(`{"type":"claude","email":"a@example.com"}`))
	if err != nil || len(authsDefault) != 1 {
		t.Fatalf("SynthesizeAuthFile default = %v, %v", authsDefault, err)
	}
	if got := authsDefault[0].RequestCompressionMode(); got != "" {
		t.Fatalf("default OAuth RequestCompressionMode() = %q, want empty", got)
	}

	// Explicit override on OAuth credential is propagated.
	authsAuto, err := SynthesizeAuthFile(ctx, "claude-auto.json", []byte(`{"type":"claude","email":"b@example.com","request_compression":"auto"}`))
	if err != nil || len(authsAuto) != 1 {
		t.Fatalf("SynthesizeAuthFile auto = %v, %v", authsAuto, err)
	}
	if got := authsAuto[0].RequestCompressionMode(); got != coreauth.RequestCompressionAuto {
		t.Fatalf("override OAuth RequestCompressionMode() = %q, want auto", got)
	}
}
