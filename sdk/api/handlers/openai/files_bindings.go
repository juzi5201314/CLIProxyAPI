package openai

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/cache"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/codexvideo"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// File IDs are upstream IDs, not capabilities issued by CPA. All authenticated
// callers share the selected project. Keep only routing data, never file bytes.
type fileBinding struct {
	auth.FilesScope
	Target  string `json:"target"`
	ChatGPT bool   `json:"chatgpt,omitempty"`
	// Only uploads can grant standalone video access. Listings, downloads and
	// metadata lookup must not grant or transfer it to another caller.
	Uploader    string `json:"uploader,omitempty"`
	RelayTarget string `json:"relay_target,omitempty"`
	ExpiresAt   int64  `json:"expires_at,omitempty"`
}

func bindingFor(a *auth.Auth, endpoint auth.FilesEndpoint, scope auth.FilesScope) fileBinding {
	account, _ := a.Metadata["account_id"].(string)
	scope.AuthID = a.ID
	target := kvstore.HashKeyPart(strings.Join([]string{a.Provider, endpoint.BaseURL, account, a.Attributes[auth.AttributeAPIKey]}, "\x00"))
	return fileBinding{FilesScope: scope, Target: target, ChatGPT: endpoint.ChatGPT}
}

func (b fileBinding) sameRoute(other fileBinding) bool {
	return b.FilesScope == other.FilesScope && b.Target == other.Target && b.ChatGPT == other.ChatGPT
}

func (b fileBinding) canView(caller string) bool {
	return b.AuthID != "" && b.Uploader != "" && b.Uploader == caller &&
		(b.ExpiresAt == 0 || time.Now().Unix() < b.ExpiresAt)
}

// A Codex key can have configured header overrides. Bind their effective
// identity too, without persisting keys or pinning expiring OAuth tokens.
func fileRelayTarget(up *http.Request) string {
	return kvstore.HashKeyPart(strings.Join([]string{
		up.Host, up.Header.Get("Authorization"), up.Header.Get("OpenAI-Project"),
		up.Header.Get("OpenAI-Organization"), up.Header.Get("ChatGPT-Account-ID"),
	}, "\x00"))
}

func (b fileBinding) requestScope(headers http.Header) (auth.FilesScope, bool) {
	project := strings.TrimSpace(headers.Get("OpenAI-Project"))
	org := strings.TrimSpace(headers.Get("OpenAI-Organization"))
	if b.AuthID == "" {
		return auth.FilesScope{Project: project, Organization: org}, true
	}
	return b.FilesScope, (project == "" || project == b.Project) && (org == "" || org == b.Organization)
}

// A single OpenAI list page can contain 10,000 IDs. Bound memory even when
// serving arbitrary upstream projects without a configured KV store.
type fileBindings struct {
	ids *cache.BoundedLRU[string, fileBinding]
	// The CLI supplies a short-lived download URL during finalization. Keep
	// only a bounded in-process set; never include a signed URL in the KV store.
	downloads *cache.BoundedLRU[string, codexDownload]
}

type codexDownload struct {
	binding fileBinding
	file    codexvideo.UploadedFile
	until   time.Time
}

func newFileBindings() *fileBindings {
	return &fileBindings{
		ids:       cache.NewBoundedLRU[string, fileBinding](32768, nil),
		downloads: cache.NewBoundedLRU[string, codexDownload](256, nil),
	}
}

func fileBindingKey(id string) string { return "cpa:files:v1:" + kvstore.HashKeyPart(id) }

func (b *fileBindings) lookup(ctx context.Context, id string) (fileBinding, error) {
	if id == "" || b == nil {
		return fileBinding{}, nil
	}
	if binding, ok := b.ids.Get(id); ok {
		return binding, nil
	}
	var binding fileBinding
	_, found, err := kvstore.KVGetJSONRequired(ctx, fileBindingKey(id), &binding)
	if err != nil {
		return fileBinding{}, err
	}
	if !found {
		return fileBinding{}, nil
	}
	if binding.AuthID == "" || binding.Target == "" {
		return fileBinding{}, errors.New("invalid upstream file binding")
	}
	b.ids.Set(strings.Clone(id), binding)
	return binding, nil
}

func (b *fileBindings) remember(ctx context.Context, id string, expiration int64, binding fileBinding, persist bool) {
	if !validUpstreamFileID(id) {
		return
	}
	// A listing by a second credential in the same project must not steal an upload pin.
	if !persist {
		if _, known := b.ids.Get(id); known {
			return
		}
	}
	if expiration > 0 {
		binding.ExpiresAt = expiration
	}
	b.ids.Set(strings.Clone(id), binding)
	if !persist {
		return
	}
	var ttl time.Duration
	if binding.ExpiresAt > 0 {
		ttl = time.Until(time.Unix(binding.ExpiresAt, 0))
		if ttl <= 0 {
			b.forget(ctx, id)
			return
		}
	}
	if _, err := kvstore.KVSetJSONRequired(ctx, fileBindingKey(id), binding, ttl); err != nil {
		log.Warn("Files: could not persist upstream credential binding")
	}
}

func (b *fileBindings) forget(ctx context.Context, id string) {
	b.ids.Delete(id)
	b.downloads.Delete(id)
	if _, _, err := kvstore.KVDelRequired(ctx, fileBindingKey(id)); err != nil {
		log.Warn("Files: could not remove upstream credential binding")
	}
}

func validUpstreamFileID(id string) bool {
	if id == "" || id == "." || id == ".." || len(id) > 1024 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}
