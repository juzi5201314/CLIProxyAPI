package auth

import (
	"context"
	"net/http"
)

// FilesScope identifies the project used by an OpenAI Files request. A scope
// with no AuthID is an external reference; it still requires native Responses.
type FilesScope struct {
	AuthID       string `json:"auth_id"`
	Project      string `json:"project,omitempty"`
	Organization string `json:"organization,omitempty"`
}

// ApplyHeaders propagates project selection, never downstream credentials.
func (scope FilesScope) ApplyHeaders(h http.Header) {
	if scope.Project != "" {
		h.Set("OpenAI-Project", scope.Project)
	}
	if scope.Organization != "" {
		h.Set("OpenAI-Organization", scope.Organization)
	}
}

type filesScopeKey struct{}

// WithFilesScope keeps file affinity independent of best-effort session pins.
func WithFilesScope(ctx context.Context, scope FilesScope) context.Context {
	return context.WithValue(ctx, filesScopeKey{}, scope)
}

// FilesScopeFromContext reports whether a Responses turn references upstream files.
func FilesScopeFromContext(ctx context.Context) (FilesScope, bool) {
	if ctx == nil {
		return FilesScope{}, false
	}
	scope, ok := ctx.Value(filesScopeKey{}).(FilesScope)
	return scope, ok
}
