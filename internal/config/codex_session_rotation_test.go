package config

import (
	"testing"

	"gopkg.in/yaml.v3"
)

func TestCodexRotateSessionOnTurnLimitConfigRoundTrip(t *testing.T) {
	cfg, err := ParseConfigBytes([]byte(`config-version: 8
api-keys:
  codex:
    - base-url: https://example.invalid/v1
      keys:
        - api-key: enabled
          rotate-session-on-turn-limit: true
          rotate-session-max-turns: 90
        - api-key: default-off
        - api-key: negative-clamped
          rotate-session-on-turn-limit: true
          rotate-session-max-turns: -5
  xai:
    - base-url: https://example.invalid/v1
      keys:
        - api-key: test
          rotate-session-on-turn-limit: true
          rotate-session-max-turns: 50
  meta:
    - keys:
        - api-key: test
          rotate-session-on-turn-limit: true
          rotate-session-max-turns: 50
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range []*Config{cfg, cfg.ForAPIKey(), cfg.CloneForRuntime()} {
		if !view.CodexKey[0].RotateSessionOnTurnLimit || view.CodexKey[0].RotateSessionMaxTurns != 90 {
			t.Fatalf("expected CodexKey[0] rotation (true, 90), got (%t, %d)", view.CodexKey[0].RotateSessionOnTurnLimit, view.CodexKey[0].RotateSessionMaxTurns)
		}
		if view.CodexKey[1].RotateSessionOnTurnLimit || view.CodexKey[1].RotateSessionMaxTurns != 0 {
			t.Fatalf("expected CodexKey[1] rotation default (false, 0), got (%t, %d)", view.CodexKey[1].RotateSessionOnTurnLimit, view.CodexKey[1].RotateSessionMaxTurns)
		}
		if view.CodexKey[2].RotateSessionMaxTurns != 0 {
			t.Fatalf("expected negative max turns clamped to 0, got %d", view.CodexKey[2].RotateSessionMaxTurns)
		}
		if view.XAIKey[0].RotateSessionOnTurnLimit || view.XAIKey[0].RotateSessionMaxTurns != 0 || view.MetaKey[0].RotateSessionOnTurnLimit || view.MetaKey[0].RotateSessionMaxTurns != 0 {
			t.Fatal("rotate-session settings must be Codex-only")
		}
	}
	raw, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := ParseConfigBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.CodexKey[0].RotateSessionOnTurnLimit || reloaded.CodexKey[0].RotateSessionMaxTurns != 90 || reloaded.CodexKey[1].RotateSessionOnTurnLimit || reloaded.CodexKey[1].RotateSessionMaxTurns != 0 {
		t.Fatal("rotate-session settings lost across YAML round trip")
	}
}
