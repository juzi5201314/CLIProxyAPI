package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizeConfiguredRequestCompression(t *testing.T) {
	cases := map[string]string{
		"":         "",
		"  ":       "",
		"auto":     "",
		"AUTO":     "",
		"zstd":     "zstd",
		" ZSTD ":   "zstd",
		"gzip":     "gzip",
		"none":     "none",
		"off":      "none",
		"disabled": "none",
		"false":    "none",
		"identity": "none",
		"bogus":    "",
	}
	for in, want := range cases {
		if got := NormalizeConfiguredRequestCompression(in); got != want {
			t.Errorf("NormalizeConfiguredRequestCompression(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestV8ConfigRequestCompressionGroupAndKeyInheritance(t *testing.T) {
	raw := []byte(`
config-version: 8
api-keys:
  claude:
    - name: my-claude
      base-url: https://claude.example.com
      request-compression: gzip
      keys:
        - api-key: sk-inherit
        - api-key: sk-override
          request-compression: none
  openai-compatibility:
    - name: my-compat
      base-url: https://compat.example.com/v1
      request-compression: zstd
      keys:
        - api-key: sk-compat
      models:
        - name: gpt-5
`)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if errWrite := os.WriteFile(path, raw, 0600); errWrite != nil {
		t.Fatalf("WriteFile: %v", errWrite)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(cfg.ClaudeKey) != 2 {
		t.Fatalf("len(ClaudeKey) = %d, want 2", len(cfg.ClaudeKey))
	}
	if cfg.ClaudeKey[0].RequestCompression != "gzip" {
		t.Fatalf("ClaudeKey[0].RequestCompression = %q, want gzip", cfg.ClaudeKey[0].RequestCompression)
	}
	if cfg.ClaudeKey[1].RequestCompression != "none" {
		t.Fatalf("ClaudeKey[1].RequestCompression = %q, want none", cfg.ClaudeKey[1].RequestCompression)
	}
	if len(cfg.OpenAICompatibility) != 1 || cfg.OpenAICompatibility[0].RequestCompression != "zstd" {
		t.Fatalf("OpenAICompatibility = %+v, want RequestCompression=zstd", cfg.OpenAICompatibility)
	}
}
