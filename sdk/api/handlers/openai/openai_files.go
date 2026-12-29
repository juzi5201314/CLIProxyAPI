package openai

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/codexvideo"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const (
	maxFileBytes         = 512 << 20
	maxFileFormBytes     = maxFileBytes + (1 << 20)
	maxFileMetadataBytes = 32 << 20
)

// Files proxies the OpenAI Files resource. One request goes to one project;
// neither errors nor missing IDs trigger a search through other credentials.
func (h *OpenAIResponsesAPIHandler) Files(c *gin.Context) {
	if c.GetString("userApiKey") == "" || c.GetString("accessProvider") == "" {
		fileError(c, 401, "invalid_api_key", "Files requires an authenticated CPA client")
		return
	}
	r := c.Request
	id := c.Param("file_id")
	if id != "" && !validUpstreamFileID(id) {
		fileError(c, 400, "invalid_file_id", "Invalid file ID")
		return
	}
	view := strings.HasSuffix(c.FullPath(), "/video/view")
	var viewParams codexvideo.ViewRequest
	if view {
		var ok bool
		if viewParams, ok = readVideoView(c); !ok {
			return
		}
	} else if r.Method == http.MethodPost {
		media, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "multipart/form-data" || params["boundary"] == "" {
			fileError(c, 400, "invalid_multipart", "Expected multipart/form-data with file and purpose")
			return
		}
		if r.ContentLength > maxFileFormBytes {
			fileError(c, 413, "file_too_large", "Files uploads are limited to 512 MiB")
			return
		}
		r.Body = http.MaxBytesReader(c.Writer, r.Body, maxFileFormBytes)
	}
	lookupID := id
	// Never forward client authentication query parameters to a provider.
	var query url.Values
	if r.Method == http.MethodGet && id == "" {
		query = r.URL.Query()
		for key := range query {
			switch key {
			case "after", "limit", "order", "purpose":
			default:
				query.Del(key)
			}
		}
		lookupID = query.Get("after")
		if lookupID != "" && !validUpstreamFileID(lookupID) {
			fileError(c, 400, "invalid_file_id", "Invalid file cursor")
			return
		}
	}
	bound, err := h.files.lookup(r.Context(), lookupID)
	if err != nil {
		fileError(c, 503, "file_binding_unavailable", "Cannot determine the file's upstream project")
		return
	}
	if view && !bound.canView(handlers.RequestCallerScope(c)) {
		fileError(c, 404, "file_not_found", "No active upload for this file and caller")
		return
	}
	scope, ok := bound.requestScope(r.Header)
	if !ok {
		fileError(c, 409, "file_project_changed", "The file belongs to a different OpenAI project")
		return
	}
	selection := auth.FilesSelection{
		AuthID:   bound.AuthID,
		Provider: r.Header.Get("X-CPA-Files-Provider"),
		Kind:     strings.TrimSpace(r.Header.Get("X-CPA-Files-Auth-Kind")),
		Model:    r.Header.Get("X-CPA-Files-Model"),
		Headers:  r.Header,
	}
	a, endpoint, release, err := h.AuthManager.AcquireFilesAuth(r.Context(), selection)
	if err != nil {
		if e, ok := errors.AsType[*auth.Error](err); ok && e.HTTPStatus >= 400 && e.HTTPStatus < 600 && (strings.HasPrefix(e.Code, "files_") || strings.HasPrefix(e.Code, "file_") || e.Code == "invalid_auth_kind") {
			if e.Code == "files_unsupported" {
				fileUnsupported(c, e.Message)
				return
			}
			fileError(c, e.HTTPStatus, e.Code, e.Message)
			return
		}
		fileError(c, 503, "files_credential_unavailable", "No available credential for the selected Files provider or model")
		return
	}
	defer release()
	binding := bindingFor(a, endpoint, scope)
	if bound.AuthID != "" && !binding.sameRoute(bound) {
		fileError(c, 409, "file_project_changed", "The upstream project for this file has changed")
		return
	}
	if id != "" && bound.AuthID != "" {
		binding = bound
	}
	videoRoute := r.Method == http.MethodPost && endpoint.SupportsVideoView(a)
	if view && !videoRoute {
		videoViewUnsupported(c)
		return
	}
	ctx := h.AuthManager.WithAuthTransport(auth.WithFilesScope(r.Context(), binding.FilesScope), a)
	ctx = auth.WithCodexExtraUserAgentsIfUnset(ctx, h.codexExtraUserAgents())
	var cfg *config.Config
	if sdkCfg := h.CurrentConfig(); sdkCfg != nil {
		cfg = &config.Config{SDKConfig: *sdkCfg}
	}
	var transport *http.Client
	if a.Provider == "codex" {
		transport = helps.NewUtlsHTTPClient(ctx, cfg, a, 0)
	} else {
		transport = helps.NewProxyAwareHTTPClient(ctx, cfg, a, 0)
	}
	client := *transport
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	content := strings.HasSuffix(c.FullPath(), "/content")
	target := endpoint.BaseURL + "/files"
	if id != "" {
		target += "/" + id
	}
	if content {
		target += "/content"
	}
	var body io.Reader
	if view && !endpoint.ChatGPT {
		target += "/video/view"
		body = viewParams.Body()
	} else if r.Method == http.MethodPost && !endpoint.ChatGPT {
		body = r.Body
	}
	up, err := http.NewRequestWithContext(ctx, r.Method, target, body)
	if err != nil {
		fileError(c, 502, "files_endpoint_invalid", "Invalid upstream Files endpoint")
		return
	}
	if view {
		up.Header.Set("Content-Type", "application/json")
		up.Header.Set("Accept", "application/json")
	} else if body != nil {
		up.ContentLength = r.ContentLength
		up.Header.Set("Content-Type", r.Header.Get("Content-Type"))
	}
	up.URL.RawQuery = query.Encode()
	if !endpoint.ChatGPT {
		scope.ApplyHeaders(up.Header)
	}
	upload := r.Method == http.MethodPost && !view
	if upload {
		binding.Uploader = handlers.RequestCallerScope(c)
		// The last CPA needs the model for connector attribution. Selection
		// hints for the local provider and credential kind are hop-local.
		if videoRoute && !endpoint.ChatGPT && selection.Model != "" {
			up.Header.Set("X-CPA-Files-Model", selection.Model)
		}
	}
	for _, key := range []string{"User-Agent", "OpenAI-Beta", "X-Client-Request-Id", "Idempotency-Key", "Range", "If-Range", "If-None-Match", "If-Modified-Since"} {
		if view && key != "User-Agent" {
			continue
		}
		if v := r.Header.Get(key); v != "" {
			up.Header.Set(key, v)
		}
	}
	if errPrepare := h.AuthManager.PrepareHttpRequest(ctx, a, up); errPrepare != nil {
		fileError(c, 502, "files_authentication_failed", "Unable to prepare the upstream Files credential")
		return
	}
	if endpoint.ChatGPT {
		account, _ := a.Metadata["account_id"].(string)
		token, _ := a.Metadata["access_token"].(string)
		if token == "" || up.Header.Get("Authorization") != "Bearer "+token {
			fileError(c, 401, "files_authentication_failed", "ChatGPT Files requires a direct Codex OAuth account")
			return
		}
		if account != "" {
			up.Header.Set("ChatGPT-Account-ID", account)
		}
	} else if upload && videoRoute {
		binding.RelayTarget = fileRelayTarget(up)
	} else if view && binding.RelayTarget != fileRelayTarget(up) {
		fileError(c, 409, "file_project_changed", "The upstream Files credential or project has changed")
		return
	}
	if view {
		serveVideoView(c, &client, up, binding, id, viewParams)
		return
	}
	forceUserData := a.Attributes[auth.AttributeForceFilePurposeUserData] == "true" && a.AuthKind() == auth.AuthKindAPIKey
	if upload && (endpoint.ChatGPT || forceUserData) {
		h.uploadFile(c, &client, up, binding)
		return
	}
	h.sendFileRequest(c, &client, up, binding, id, content)
}

func (h *OpenAIResponsesAPIHandler) sendFileRequest(c *gin.Context, client *http.Client, up *http.Request, binding fileBinding, id string, content bool) {
	resp, err := client.Do(up)
	if err != nil {
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			fileError(c, 413, "file_too_large", "Files uploads are limited to 512 MiB")
			return
		}
		fileError(c, 502, "upstream_files_error", "The upstream Files request failed")
		return
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Warn("Files: closing upstream response failed")
		}
	}()
	h.forwardFileResponse(c, client, resp, binding, id, content)
}

// A signed PUT or a purpose override needs the individual parts. Keep large
// files on temporary storage and stream them without a second copy.
func (h *OpenAIResponsesAPIHandler) uploadFile(c *gin.Context, client *http.Client, up *http.Request, binding fileBinding) {
	r := c.Request
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			fileError(c, 413, "file_too_large", "Files uploads are limited to 512 MiB")
			return
		}
		fileError(c, 400, "invalid_multipart", "Unable to read multipart file")
		return
	}
	form := r.MultipartForm
	defer func() {
		if err := form.RemoveAll(); err != nil {
			log.Warn("Files: temporary upload cleanup failed")
		}
	}()
	if len(form.File) != 1 || len(form.File["file"]) != 1 {
		fileError(c, 400, "invalid_multipart", "Expected a single file")
		return
	}
	if binding.ChatGPT {
		if len(form.Value["purpose"]) != 1 {
			fileError(c, 400, "invalid_multipart", "Expected a single purpose")
			return
		}
		if form.Value["purpose"][0] != "user_data" || len(form.Value) != 1 {
			fileUnsupported(c, "ChatGPT Codex uploads support purpose=user_data without an expiration policy")
			return
		}
	}
	part := form.File["file"][0]
	if part.Size > maxFileBytes {
		fileError(c, 413, "file_too_large", "Files uploads are limited to 512 MiB")
		return
	}
	if part.Size == 0 {
		fileError(c, 400, "empty_file", "File is empty")
		return
	}
	f, err := part.Open()
	if err != nil {
		fileError(c, 500, "file_read_failed", "Cannot open multipart upload")
		return
	}
	defer func() {
		if errClose := f.Close(); errClose != nil {
			log.Warn("Files: temporary file close failed")
		}
	}()
	if !binding.ChatGPT {
		if errRewrite := setUserDataUpload(up, form, part, f); errRewrite != nil {
			fileError(c, 400, "invalid_multipart", "Cannot set file purpose to user_data")
			return
		}
		h.sendFileRequest(c, client, up, binding, "", false)
		return
	}
	remote := codexFilesRemote(client, up)
	name := part.Filename
	model := ""
	if strings.HasPrefix(strings.ToLower(part.Header.Get("Content-Type")), "video/") || strings.HasSuffix(strings.ToLower(name), ".mp4") || strings.HasSuffix(strings.ToLower(name), ".webm") {
		model = strings.TrimSpace(r.Header.Get("X-CPA-Files-Model"))
	}
	uploaded, err := remote.UploadFile(r.Context(), name, f, part.Size, model)
	if err != nil {
		code := 502
		if status, ok := errors.AsType[interface {
			error
			StatusCode() int
		}](err); ok {
			code = status.StatusCode()
		}
		if code == 404 || code == 405 || code == 501 {
			fileUnsupported(c, fmt.Sprintf("ChatGPT file upload returned HTTP %d", code))
			return
		}
		fileError(c, code, "upstream_files_error", fmt.Sprintf("ChatGPT file upload failed (HTTP %d)", code))
		return
	}
	now := time.Now()
	h.files.remember(r.Context(), uploaded.ID, 0, binding, true)
	h.files.downloads.Set(uploaded.ID, codexDownload{binding: binding, file: uploaded, until: now.Add(5 * time.Minute)})
	c.JSON(http.StatusOK, gin.H{
		"object": "file", "id": uploaded.ID, "bytes": part.Size, "filename": uploaded.Name,
		"created_at": now.Unix(), "purpose": "user_data", "status": "processed",
	})
}

// Build only the multipart framing in memory. The file reader stays between
// the opening and closing boundaries, with an exact length for strict gateways.
func setUserDataUpload(up *http.Request, form *multipart.Form, part *multipart.FileHeader, file io.Reader) error {
	var framing bytes.Buffer
	writer := multipart.NewWriter(&framing)
	form.Value["purpose"] = []string{"user_data"}
	for field, values := range form.Value {
		for _, value := range values {
			if err := writer.WriteField(field, value); err != nil {
				return err
			}
		}
	}
	if _, err := writer.CreatePart(part.Header); err != nil {
		return err
	}
	prefixLen := framing.Len()
	if err := writer.Close(); err != nil {
		return err
	}
	data := framing.Bytes()
	up.Body = io.NopCloser(io.MultiReader(bytes.NewReader(data[:prefixLen]), file, bytes.NewReader(data[prefixLen:])))
	up.ContentLength = int64(len(data)) + part.Size
	up.Header.Set("Content-Type", writer.FormDataContentType())
	return nil
}
