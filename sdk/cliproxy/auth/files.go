package auth

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	core "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

// FilesEndpoint describes the file service belonging to a single inference credential.
// Only the direct ChatGPT backend uses the signed, three-step Codex upload protocol.
type FilesEndpoint struct {
	BaseURL string
	ChatGPT bool
}

// ResolveFilesEndpoint never takes a destination from a client request.
func ResolveFilesEndpoint(ctx context.Context, a *Auth, headers http.Header) (FilesEndpoint, bool) {
	if a == nil || isAuthDisabled(a) {
		return FilesEndpoint{}, false
	}
	base := strings.TrimRight(strings.TrimSpace(a.Attributes["base_url"]), "/")
	kind := a.AuthKind()
	if kind == "" && a.Attributes["compat_name"] == "" {
		return FilesEndpoint{}, false
	}
	provider := strings.ToLower(strings.TrimSpace(a.Provider))
	if provider == "codex" && !IsCodexUseSIWCForRequest(ctx, a, headers) && kind == AuthKindOAuth && (base == "" || base == "https://chatgpt.com/backend-api/codex" || base == "https://chatgpt.com/backend-api") {
		return FilesEndpoint{BaseURL: "https://chatgpt.com/backend-api", ChatGPT: true}, true
	}
	if base == "" && (provider == "codex" || provider == "openai") {
		base = "https://api.openai.com/v1"
	}
	if provider != "codex" && provider != "openai" && provider != "openai-compatibility" && a.Attributes["compat_name"] == "" {
		return FilesEndpoint{}, false
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return FilesEndpoint{}, false
	}
	return FilesEndpoint{BaseURL: base}, true
}

// SupportsVideoView checks a resolved Files route, not the legacy inference
// bridge. Only a direct ChatGPT account or a configured Codex key upstream
// can serve this extension. The public OpenAI API has a different protocol.
func (ep FilesEndpoint) SupportsVideoView(a *Auth) bool {
	if a == nil || !strings.EqualFold(a.Provider, "codex") || isAuthDisabled(a) {
		return false
	}
	if ep.ChatGPT {
		account, _ := a.Metadata["account_id"].(string)
		return a.AuthKind() == AuthKindOAuth && strings.TrimSpace(account) != "" && a.Attributes[AttributeAPIKey] == ""
	}
	if a.AuthKind() != AuthKindAPIKey || strings.TrimSpace(a.Attributes[AttributeAPIKey]) == "" {
		return false
	}
	u, err := url.Parse(ep.BaseURL)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	return host != "api.openai.com" && !strings.HasSuffix(host, ".api.openai.com") &&
		host != "chatgpt.com" && !strings.HasSuffix(host, ".chatgpt.com")
}

// FilesSelection narrows scheduling without requiring a model in the Files wire format.
type FilesSelection struct {
	Provider string
	Kind     string
	Model    string
	AuthID   string
	Headers  http.Header
}

// AcquireFilesAuth schedules and prepares exactly one upstream. The caller must
// hold the returned release function until the transfer (including download) ends.
func (m *Manager) AcquireFilesAuth(ctx context.Context, selection FilesSelection) (*Auth, FilesEndpoint, func(), error) {
	fail := func(status int, code, reason string) (*Auth, FilesEndpoint, func(), error) {
		return nil, FilesEndpoint{}, nil, &Error{Code: code, Message: reason, HTTPStatus: status}
	}
	if m == nil || m.HomeEnabled() {
		return fail(503, "files_routing_unavailable", "Files requires a local credential pool; Home cannot guarantee file affinity")
	}
	selection.Provider = strings.TrimSpace(selection.Provider)
	selection.Model = strings.TrimSpace(selection.Model)
	ctx = m.withCodexClientRequest(ctx, false, true, selection.Headers)
	kind := normalizeAuthKind(selection.Kind)
	if selection.Kind != "" && kind == "" {
		return fail(400, "invalid_auth_kind", "X-CPA-Files-Auth-Kind must be oauth or api_key")
	}
	unsupported := false
	match := func(a *Auth) bool {
		if a == nil || (selection.AuthID != "" && a.ID != selection.AuthID) || (kind != "" && a.AuthKind() != kind) {
			return false
		}
		if p := selection.Provider; p != "" && !strings.EqualFold(p, executorKeyFromAuth(a)) && !strings.EqualFold(p, a.Provider) && !strings.EqualFold(p, a.Attributes["compat_name"]) {
			return false
		}
		_, ok := ResolveFilesEndpoint(ctx, a, selection.Headers)
		if !ok && !isAuthDisabled(a) {
			unsupported = true
		}
		return ok
	}
	var providers []string
	tried := make(map[string]struct{})
	m.mu.RLock()
	for id, a := range m.auths {
		if !match(a) {
			tried[id] = struct{}{}
			continue
		}
		provider := executorKeyFromAuth(a)
		if provider == "" {
			continue
		}
		if !slices.Contains(providers, provider) {
			providers = append(providers, provider)
		}
	}
	m.mu.RUnlock()
	if len(providers) == 0 {
		if selection.AuthID != "" {
			return fail(409, "file_credential_unavailable", "The file belongs to a different or unavailable upstream credential")
		}
		if unsupported {
			return fail(http.StatusNotImplemented, "files_unsupported", "The selected upstream does not expose an OpenAI-compatible Files endpoint")
		}
		return fail(503, "files_provider_unavailable", "No configured OpenAI-compatible or Codex credential matches this Files request")
	}
	slices.Sort(providers)
	opts := core.Options{Headers: selection.Headers, Metadata: map[string]any{}}
	if selection.AuthID != "" {
		opts.Metadata[core.PinnedAuthMetadataKey] = selection.AuthID
	}
	a, exec, _, lease, err := m.pickAndAcquireNextMixed(ctx, providers, selection.Model, opts, tried)
	if err != nil {
		return nil, FilesEndpoint{}, nil, unwrapExecutionBoundaryError(err)
	}
	if !match(a) || m.HomeEnabled() {
		lease.Release()
		return fail(409, "file_credential_unavailable", "Files credential changed during selection")
	}
	prepared, err := m.prepareRequestAuth(ctx, exec, a)
	if err != nil {
		lease.Release()
		return nil, FilesEndpoint{}, nil, err
	}
	if !match(prepared) || prepared.ID != a.ID {
		lease.Release()
		return fail(409, "file_credential_unavailable", "Files credential changed during preparation")
	}
	endpoint, _ := ResolveFilesEndpoint(ctx, prepared, selection.Headers)
	return prepared, endpoint, lease.Release, nil
}
