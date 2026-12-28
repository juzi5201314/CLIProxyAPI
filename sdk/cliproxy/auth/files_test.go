package auth

import (
	"errors"
	"net/http"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
)

func TestResolveFilesEndpoint(t *testing.T) {
	const public = "https://api.openai.com/v1"
	const backend = "https://chatgpt.com/backend-api"
	oauth := &Auth{Provider: "codex", Metadata: map[string]any{"access_token": "original", "account_id": "test"}}
	siwc := oauth.Clone()
	siwc.Attributes = map[string]string{"use_siwc": "true"}
	for _, tc := range []struct {
		name    string
		a       *Auth
		headers http.Header
		want    string
	}{
		{"oauth", oauth, nil, backend},
		{"siwc", siwc, nil, public},
		{"codex client", siwc, http.Header{"User-Agent": {"codex_cli_rs/0.177.4"}}, backend},
		{"key", &Auth{Provider: "codex", Attributes: map[string]string{"api_key": "key"}}, nil, public},
		{"compatible", &Auth{Provider: "service", Attributes: map[string]string{"api_key": "key", "compat_name": "Service", "base_url": "https://example.invalid/custom/v1/"}}, nil, "https://example.invalid/custom/v1"},
		{"unrelated", &Auth{Provider: "claude", Attributes: map[string]string{"base_url": "https://example.invalid"}}, nil, ""},
		{"disabled", &Auth{Provider: "openai", Disabled: true}, nil, ""},
		{"invalid", &Auth{Provider: "openai", Attributes: map[string]string{"base_url": "https://user@host.invalid/v1"}}, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ep, ok := ResolveFilesEndpoint(t.Context(), tc.a, tc.headers)
			if ok != (tc.want != "") || ep.BaseURL != tc.want || ep.ChatGPT != (tc.want == backend) {
				t.Fatalf("endpoint=%+v ok=%v", ep, ok)
			}
		})
	}
}

func TestAcquireFilesAuthBindsAndFilters(t *testing.T) {
	m := NewManager(nil, nil, nil)
	m.RegisterExecutor(new(videoTestExecutor))
	for _, a := range []*Auth{
		{ID: "files-sdk-oauth", Provider: "codex", Status: StatusActive, Metadata: map[string]any{"access_token": "secret", "account_id": "account"}},
		{ID: "files-sdk-key", Provider: "codex", Status: StatusActive, Attributes: map[string]string{"api_key": "secret", "priority": "100"}},
	} {
		if _, err := m.Register(t.Context(), a); err != nil {
			t.Fatal(err)
		}
		registry.GetGlobalRegistry().RegisterClient(a.ID, a.Provider, []*registry.ModelInfo{{ID: a.ID + "-model"}})
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(a.ID) })
	}
	for _, sel := range []FilesSelection{{Provider: "codex", Kind: "oauth"}, {Model: "files-sdk-oauth-model"}, {AuthID: "files-sdk-oauth"}} {
		a, ep, release, err := m.AcquireFilesAuth(t.Context(), sel)
		if err != nil {
			t.Fatalf("selection %+v: %v", sel, err)
		}
		release()
		if a.ID != "files-sdk-oauth" || !ep.ChatGPT {
			t.Fatalf("wrong Files selection: %s", a.ID)
		}
	}
	for _, sel := range []FilesSelection{{AuthID: "gone"}, {AuthID: "files-sdk-oauth", Kind: "api-key"}, {AuthID: "files-sdk-oauth", Provider: "other"}} {
		_, _, _, err := m.AcquireFilesAuth(t.Context(), sel)
		if e, ok := errors.AsType[*Error](err); !ok || e.HTTPStatus != 409 {
			t.Fatalf("should reject incompatible selection %+v: %v", sel, err)
		}
	}
}
