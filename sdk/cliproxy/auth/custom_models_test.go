package auth

import (
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
)

func TestParseCredentialModelsRaw(t *testing.T) {
	openAPITrue := true
	raw := []any{
		" gemini-3.5-pro-preview ",
		map[string]any{
			"name":          "deepseek-ai/deepseek-v4.1-flash-maas",
			"alias":         "ds-flash",
			"display-name":  "DeepSeek Flash",
			"fork":          true,
			"force-mapping": true,
			"openapi":       true,
		},
		map[string]any{
			"name":  "gemini-3.5-pro-preview",
			"alias": "gemini-3.5-pro-preview",
		},
		map[string]any{
			"name":  "minimax-m3.1-flash",
			"alias": "MiniMax-M3.1-Flash",
		},
	}

	got, err := ParseCredentialModelsRaw(raw)
	if err != nil {
		t.Fatalf("ParseCredentialModelsRaw error: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("len(got) = %d, want 3: %#v", len(got), got)
	}
	if got[0].Name != "gemini-3.5-pro-preview" || got[0].Alias != "" {
		t.Fatalf("got[0] = %#v, want bare gemini-3.5-pro-preview", got[0])
	}
	if got[1].Name != "deepseek-ai/deepseek-v4.1-flash-maas" || got[1].Alias != "ds-flash" || got[1].DisplayName != "DeepSeek Flash" || !got[1].Fork || !got[1].ForceMapping || got[1].OpenAPI == nil || *got[1].OpenAPI != openAPITrue {
		t.Fatalf("got[1] = %#v, want full structured entry", got[1])
	}
	if got[2].Name != "minimax-m3.1-flash" || got[2].Alias != "MiniMax-M3.1-Flash" {
		t.Fatalf("got[2] = %#v, want case-only alias preserved", got[2])
	}

	invalidCases := []any{
		"not-an-array",
		123,
		[]any{42},
		[]any{map[string]any{"alias": "missing-name"}},
		[]any{map[string]any{"name": "   "}},
		[]any{map[string]any{"name": "ok", "fork": "yes"}},
		[]any{map[string]any{"name": "ok", "openapi": "true"}},
	}
	for _, tc := range invalidCases {
		if _, errInvalid := ParseCredentialModelsRaw(tc); errInvalid == nil {
			t.Fatalf("expected error for invalid input %#v", tc)
		}
	}
}

func TestApplyAuthCustomModelsMetadataAndClearing(t *testing.T) {
	openAPITrue := true
	auth := &Auth{
		Provider: "vertex",
		Metadata: map[string]any{
			"openapi":          true,
			"openapi_location": " global ",
			"models": []CredentialModel{
				{Name: "gemini-3.5-pro-preview", DisplayName: "Gemini 3.5 Pro"},
				{Name: "deepseek-ai/deepseek-v4.1-flash-maas", Alias: "ds-flash", Fork: true, OpenAPI: &openAPITrue},
			},
		},
	}

	ApplyAuthCustomModelsMetadata(auth, auth.Metadata)

	if auth.Attributes[AttributeCustomModels] == "" {
		t.Fatal("expected custom_models attribute to be populated")
	}
	if auth.Attributes["model_aliases"] == "" {
		t.Fatal("expected model_aliases attribute to be populated")
	}
	if auth.Attributes["openapi_models"] == "" {
		t.Fatal("expected legacy openapi_models attribute to be populated")
	}
	if auth.Attributes["openapi"] != "true" || auth.Attributes["openapi_location"] != "global" {
		t.Fatalf("unexpected vertex openapi attrs: %v", auth.Attributes)
	}
	if auth.Attributes[AttributeVertexModelOpenAPI] == "" {
		t.Fatal("expected vertex_model_openapi attribute to be populated")
	}

	// Clearing metadata must also clear every derived attribute.
	delete(auth.Metadata, "models")
	delete(auth.Metadata, "openapi")
	delete(auth.Metadata, "openapi_location")
	ApplyAuthCustomModelsMetadata(auth, auth.Metadata)

	for _, key := range []string{AttributeCustomModels, "model_aliases", "openapi_models", "openapi", "openapi_location", AttributeVertexModelOpenAPI} {
		if _, exists := auth.Attributes[key]; exists {
			t.Fatalf("expected stale attribute %q to be deleted after clearing metadata, got %q", key, auth.Attributes[key])
		}
	}
}

func TestAppendOAuthCustomModels_SkipsAPIKeyAndMarksUserDefined(t *testing.T) {
	base := []*registry.ModelInfo{{ID: "claude-sonnet-4-5", Type: "claude", OwnedBy: "anthropic"}}
	auth := &Auth{
		Provider: "claude",
		Metadata: map[string]any{
			"models": []CredentialModel{
				{Name: "claude-unlisted-preview", DisplayName: "Claude Unlisted"},
			},
		},
	}
	ApplyAuthCustomModelsMetadata(auth, auth.Metadata)

	// API key auths ignore OAuth custom models.
	if outAPIKey := AppendOAuthCustomModels("claude", AuthKindAPIKey, auth, base, nil); len(outAPIKey) != 1 {
		t.Fatalf("expected API key auth to keep only base model, got %d", len(outAPIKey))
	}

	outOAuth := AppendOAuthCustomModels("claude", "oauth", auth, base, nil)
	if len(outOAuth) != 2 {
		t.Fatalf("len(outOAuth) = %d, want 2", len(outOAuth))
	}
	added := outOAuth[1]
	if added.ID != "claude-unlisted-preview" || added.DisplayName != "Claude Unlisted" || !added.UserDefined || added.OwnedBy != "anthropic" || added.Type != "claude" {
		t.Fatalf("unexpected custom model info: %+v", added)
	}
}
