package cliproxy

import (
	"context"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestRegisterModelsForAuth_OAuthCustomModelsAcrossProviders(t *testing.T) {
	cases := []struct {
		name        string
		provider    string
		customModel string
		alias       string
		prefix      string
		wantOwnedBy string
	}{
		{
			name:        "vertex direct and aliased custom models",
			provider:    "vertex",
			customModel: "gemini-3.5-pro-unlisted",
			alias:       "v-35-pro",
			prefix:      "gcp",
			wantOwnedBy: "google",
		},
		{
			name:        "claude oauth custom model",
			provider:    "claude",
			customModel: "claude-sonnet-next-unlisted",
			wantOwnedBy: "anthropic",
		},
		{
			name:        "codex oauth custom model",
			provider:    "codex",
			customModel: "gpt-6.5-codex-unlisted",
			alias:       "codex-next",
			wantOwnedBy: "openai",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			manager := coreauth.NewManager(nil, nil, nil)
			svc := &Service{cfg: cfg, coreManager: manager}

			entry := coreauth.CredentialModel{Name: tc.customModel}
			if tc.alias != "" {
				entry.Alias = tc.alias
				entry.Fork = true
			}
			auth := &coreauth.Auth{
				ID:       "test-oauth-custom-" + tc.provider,
				Provider: tc.provider,
				Prefix:   tc.prefix,
				Status:   coreauth.StatusActive,
				Attributes: map[string]string{
					"auth_kind": "oauth",
				},
				Metadata: map[string]any{
					"type":   tc.provider,
					"models": []coreauth.CredentialModel{entry},
				},
			}
			coreauth.ApplyAuthCustomModelsMetadata(auth, auth.Metadata)

			t.Cleanup(func() {
				GlobalModelRegistry().UnregisterClient(auth.ID)
			})

			registered, errReg := manager.Register(context.Background(), auth)
			if errReg != nil {
				t.Fatalf("Register auth error: %v", errReg)
			}
			svc.registerModelsForAuth(context.Background(), registered)

			if !GlobalModelRegistry().ClientSupportsModel(auth.ID, tc.customModel) {
				t.Fatalf("expected %s auth to support custom model %q", tc.provider, tc.customModel)
			}
			if tc.alias != "" {
				if !GlobalModelRegistry().ClientSupportsModel(auth.ID, tc.alias) {
					t.Fatalf("expected %s auth to support custom alias %q", tc.provider, tc.alias)
				}
				if got := manager.ResolveExecutionModel(registered, tc.alias); got != tc.customModel {
					t.Fatalf("ResolveExecutionModel(%q) = %q, want %q", tc.alias, got, tc.customModel)
				}
			}
			if tc.prefix != "" {
				prefixed := tc.prefix + "/" + tc.customModel
				if !GlobalModelRegistry().ClientSupportsModel(auth.ID, prefixed) {
					t.Fatalf("expected %s auth to support prefixed custom model %q", tc.provider, prefixed)
				}
			}

			var found *ModelInfo
			for _, m := range GlobalModelRegistry().GetModelsForClient(auth.ID) {
				if m != nil && m.ID == tc.customModel {
					found = m
					break
				}
			}
			if found == nil {
				t.Fatalf("custom model %q missing from registered models", tc.customModel)
			}
			if !found.UserDefined {
				t.Fatalf("custom model %q UserDefined = false, want true", tc.customModel)
			}
			if found.OwnedBy != tc.wantOwnedBy {
				t.Fatalf("custom model %q OwnedBy = %q, want %q", tc.customModel, found.OwnedBy, tc.wantOwnedBy)
			}
		})
	}
}

func TestAntigravityModelsForHintsWithConfig_IncludesCustomModels(t *testing.T) {
	svc := &Service{cfg: &config.Config{}}
	auth := &coreauth.Auth{
		ID:       "ag-custom-models-test",
		Provider: "antigravity",
		Status:   coreauth.StatusActive,
		Attributes: map[string]string{
			"auth_kind": "oauth",
		},
		Metadata: map[string]any{
			"type": "antigravity",
			"models": []coreauth.CredentialModel{
				{Name: "gemini-unlisted-ag-preview"},
			},
		},
	}
	coreauth.ApplyAuthCustomModelsMetadata(auth, auth.Metadata)

	hints := antigravityModelCapabilityHints{
		ModelIDs: map[string]struct{}{},
	}
	models := svc.antigravityModelsForHintsWithConfig(auth, hints, &config.Config{})
	found := false
	for _, m := range models {
		if m != nil && m.ID == "gemini-unlisted-ag-preview" && m.UserDefined {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected antigravity custom model to be included even when upstream probe omitted it, got %#v", models)
	}
}
