package helps

import (
	"context"
	"net/http"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

func applyProviderRule(cfg *config.Config, auth *cliproxyauth.Auth) *ojson.Doc {
	doc := ojson.NewDocString(`{"model":"gpt-5"}`)
	ApplyPayloadConfigWithRequestAndAuthDoc(cfg, "gpt-5", "openai", "openai", "", doc, nil, "", "", http.Header{}, auth)
	return doc
}

func TestPayloadProviderRuleMatchesProviderEntryNames(t *testing.T) {
	tests := []struct {
		name      string
		provider  string
		authAttrs map[string]string
	}{
		{name: "provider_name", provider: "deepseek-main", authAttrs: map[string]string{"provider_name": "deepseek-main"}},
		{name: "compat_name", provider: "compat-main", authAttrs: map[string]string{"compat_name": "compat-main"}},
		{name: "trim and case insensitive", provider: " DeepSeek-Main ", authAttrs: map[string]string{"provider_name": "deepseek-main"}},
		{name: "provider_name takes precedence", provider: "deepseek-main", authAttrs: map[string]string{"provider_name": "deepseek-main", "compat_name": "other"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{Payload: config.PayloadConfig{
				Override: []config.PayloadRule{{
					Models: []config.PayloadModelRule{{Name: "gpt-*", Provider: tt.provider}},
					Params: map[string]any{"provider": map[string]any{"order": []any{"provider_a"}}},
				}},
			}}
			doc := applyProviderRule(cfg, &cliproxyauth.Auth{Attributes: tt.authAttrs})
			if got := doc.Get("provider.order.0").String(); got != "provider_a" {
				t.Fatalf("provider rule did not apply: %s", doc.String())
			}
		})
	}
}

func TestPayloadProviderRuleSkipsMissingOrMismatchedProvider(t *testing.T) {
	cfg := &config.Config{Payload: config.PayloadConfig{
		Override: []config.PayloadRule{{
			Models: []config.PayloadModelRule{{Name: "gpt-*", Provider: "deepseek-main"}},
			Params: map[string]any{"provider": map[string]any{"order": []any{"provider_a"}}},
		}},
	}}
	tests := []struct {
		name string
		auth *cliproxyauth.Auth
	}{
		{name: "nil auth", auth: nil},
		{name: "empty attributes", auth: &cliproxyauth.Auth{}},
		{name: "empty attributes map", auth: &cliproxyauth.Auth{Attributes: map[string]string{}}},
		{name: "other provider_name", auth: &cliproxyauth.Auth{Attributes: map[string]string{"provider_name": "other"}}},
		{name: "other compat_name", auth: &cliproxyauth.Auth{Attributes: map[string]string{"compat_name": "other"}}},
		{name: "provider_name shadows compat_name", auth: &cliproxyauth.Auth{Attributes: map[string]string{"provider_name": "other", "compat_name": "deepseek-main"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc := applyProviderRule(cfg, tt.auth)
			if doc.Get("provider").Exists() {
				t.Fatalf("rule should be skipped silently: %s", doc.String())
			}
		})
	}
}

func TestPayloadProviderRuleEmptyProviderMatchesAny(t *testing.T) {
	cfg := &config.Config{Payload: config.PayloadConfig{
		Override: []config.PayloadRule{{
			Models: []config.PayloadModelRule{{Name: "gpt-*"}},
			Params: map[string]any{"provider": map[string]any{"order": []any{"provider_a"}}},
		}},
	}}
	for _, auth := range []*cliproxyauth.Auth{
		nil,
		{Attributes: map[string]string{"provider_name": "any"}},
		{Attributes: map[string]string{"compat_name": "any"}},
	} {
		doc := applyProviderRule(cfg, auth)
		if got := doc.Get("provider.order.0").String(); got != "provider_a" {
			t.Fatalf("unrestricted rule should apply for auth %+v: %s", auth, doc.String())
		}
	}
}

func TestPayloadProviderRuleScopesAllRuleFamilies(t *testing.T) {
	models := func(provider string) []config.PayloadModelRule {
		return []config.PayloadModelRule{{Name: "gpt-*", Provider: provider}}
	}
	cfg := &config.Config{Payload: config.PayloadConfig{
		Default:     []config.PayloadRule{{Models: models("p1"), Params: map[string]any{"default_only": "d"}}},
		DefaultRaw:  []config.PayloadRule{{Models: models("p1"), Params: map[string]any{"default_raw": `{"a":1}`}}},
		Override:    []config.PayloadRule{{Models: models("p1"), Params: map[string]any{"existing": "new"}}},
		OverrideRaw: []config.PayloadRule{{Models: models("p1"), Params: map[string]any{"raw_override": `[1,2]`}}},
		Replace: []config.PayloadReplaceRule{{
			Models:       models("p1"),
			Target:       config.PayloadReplaceTarget{Paths: []string{"metadata.description"}},
			Replacements: []config.PayloadReplacement{{"hero": "friend"}},
		}},
		Filter: []config.PayloadFilterRule{{Models: models("p1"), Params: []string{"remove_me"}}},
	}}
	const source = `{"model":"gpt-5","existing":"old","remove_me":"x","metadata":{"description":"hero"}}`

	matched := ojson.NewDocString(source)
	ApplyPayloadConfigWithRequestAndAuthDoc(cfg, "gpt-5", "openai", "openai", "", matched, nil, "", "", http.Header{}, &cliproxyauth.Auth{Attributes: map[string]string{"provider_name": "p1"}})
	if matched.Get("default_only").String() != "d" ||
		matched.Get("default_raw.a").Int() != 1 ||
		matched.Get("existing").String() != "new" ||
		matched.Get("raw_override.1").Int() != 2 ||
		matched.Get("metadata.description").String() != "friend" ||
		matched.Get("remove_me").Exists() {
		t.Fatalf("expected every rule family to apply for p1: %s", matched.String())
	}

	skipped := ojson.NewDocString(source)
	ApplyPayloadConfigWithRequestAndAuthDoc(cfg, "gpt-5", "openai", "openai", "", skipped, nil, "", "", http.Header{}, &cliproxyauth.Auth{Attributes: map[string]string{"provider_name": "p2"}})
	if skipped.Get("existing").String() != "old" ||
		skipped.Get("remove_me").String() != "x" ||
		skipped.Get("metadata.description").String() != "hero" ||
		skipped.Get("default_only").Exists() ||
		skipped.Get("default_raw").Exists() ||
		skipped.Get("raw_override").Exists() {
		t.Fatalf("expected every rule family to be skipped for p2: %s", skipped.String())
	}
}

func TestPayloadProviderFinalizerPassesAuth(t *testing.T) {
	cfg := &config.Config{Payload: config.PayloadConfig{
		Override: []config.PayloadRule{{
			Models: []config.PayloadModelRule{{Name: "gpt-*", Provider: "deepseek-main"}},
			Params: map[string]any{"provider": map[string]any{"order": []any{"provider_a"}}},
		}},
	}}
	req := cliproxyexecutor.Request{Model: "gpt-5"}
	opts := cliproxyexecutor.Options{Headers: http.Header{}}
	body := []byte(`{"model":"gpt-5"}`)

	finalizeMatched := NewPayloadFinalizer(cfg, "openai", "gpt-5", "openai", "", nil, req, opts, &cliproxyauth.Auth{Attributes: map[string]string{"provider_name": "deepseek-main"}})
	outMatched := FinalizePayload(WithPayloadFinalizer(context.Background(), finalizeMatched), body)
	if ojson.GetBytes(outMatched, "provider.order.0").String() != "provider_a" {
		t.Fatalf("finalizer did not apply matching provider rule: %s", outMatched)
	}

	finalizeSkipped := NewPayloadFinalizer(cfg, "openai", "gpt-5", "openai", "", nil, req, opts, &cliproxyauth.Auth{Attributes: map[string]string{"provider_name": "other"}})
	outSkipped := FinalizePayload(WithPayloadFinalizer(context.Background(), finalizeSkipped), body)
	if ojson.GetBytes(outSkipped, "provider").Exists() {
		t.Fatalf("finalizer applied mismatched provider rule: %s", outSkipped)
	}
}

func TestPayloadProviderRulesRetainExplicitMediaServiceTier(t *testing.T) {
	auth := &cliproxyauth.Auth{Attributes: map[string]string{"compat_name": "images", "service_tier": "priority"}}
	cfg := &config.Config{Payload: config.PayloadConfig{Default: []config.PayloadRule{{
		Models: []config.PayloadModelRule{{Name: "*", Provider: "images"}},
		Params: map[string]any{"service_tier": "from-rule"},
	}}}}
	for body, want := range map[string]string{
		`{"model":"image"}`: "from-rule",
		`{"model":"image","service_tier":"from-client"}`: "from-client",
	} {
		req := cliproxyexecutor.Request{Model: "image", Payload: []byte(body)}
		out, _, err := ApplyMediaPayloadConfig(cfg, "openai", "image", "openai", req.Payload, "application/json", req, cliproxyexecutor.Options{}, auth)
		if err != nil || ojson.GetBytes(out, "service_tier").String() != want {
			t.Errorf("media payload %s: got %s, err=%v, want service_tier=%q", body, out, err, want)
		}
	}
}
