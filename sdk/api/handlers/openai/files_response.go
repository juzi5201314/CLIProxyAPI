package openai

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
)

func fileError(c *gin.Context, status int, code, message string) {
	kind := "invalid_request_error"
	if status >= 500 {
		kind = "server_error"
	} else if status == 401 {
		kind = "authentication_error"
	}
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"message": message, "code": code, "type": kind, "param": nil}})
}

func fileUnsupported(c *gin.Context, reason string) {
	fileError(c, http.StatusNotImplemented, "upstream_files_unsupported", fmt.Sprintf("The selected upstream does not support %s %s: %s", c.Request.Method, c.FullPath(), reason))
}

// Distinguish a nonexistent file from a provider that does not expose a Files
// route. Do not recast permission, validation or rate-limit errors as missing APIs.
func unsupportedFilesResponse(status int, id string, body []byte) bool {
	if status == http.StatusMethodNotAllowed || status == http.StatusNotImplemented {
		return true
	}
	code := strings.ToLower(ojson.GetBytesNoCopy(body, "error.code").String())
	switch code {
	case "unsupported_endpoint", "endpoint_not_found", "unsupported_api", "not_implemented", "route_not_found":
		return true
	case "file_not_found", "invalid_file_id":
		return false
	}
	if status != http.StatusNotFound {
		return false
	}
	if id == "" {
		return true
	}
	if strings.EqualFold(ojson.GetBytesNoCopy(body, "detail").String(), "Not Found") {
		return true
	}
	msg := strings.ToLower(strings.TrimSpace(string(body)))
	switch msg {
	case "", "not found", "404 page not found":
		return true
	}
	for _, hint := range []string{"unknown endpoint", "invalid url", "cannot get /", "cannot delete /"} {
		if strings.Contains(msg, hint) {
			return true
		}
	}
	return false
}

func (h *OpenAIResponsesAPIHandler) forwardFileResponse(c *gin.Context, client *http.Client, resp *http.Response, binding fileBinding, id string, content bool) {
	status := resp.StatusCode
	for _, key := range []string{"X-Request-Id", "OpenAI-Processing-Ms", "Retry-After", "X-RateLimit-Limit-Requests", "X-RateLimit-Remaining-Requests", "X-RateLimit-Reset-Requests"} {
		if v := resp.Header.Get(key); v != "" {
			c.Header(key, v)
		}
	}
	if status == http.StatusNotModified {
		c.Status(status)
		return
	}
	if status >= 300 && status < 400 {
		fileError(c, 502, "upstream_files_redirect", "The upstream Files endpoint returned an unexpected redirect")
		return
	}
	if status >= 400 {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err == nil && unsupportedFilesResponse(status, id, raw) {
			// Only a missing content route permits use of the finalized link.
			// A permission denial or a missing file must never be bypassed.
			if content && binding.ChatGPT && client != nil && h.forwardCodexDownload(c, client, id, binding) {
				return
			}
			fileUnsupported(c, fmt.Sprintf("upstream returned HTTP %d", status))
			return
		}
		if err == nil && !binding.ChatGPT && ojson.ValidBytes(raw) && ojson.GetBytesNoCopy(raw, "error").IsObject() {
			c.Data(status, "application/json", raw)
			return
		}
		fileError(c, status, "upstream_files_error", fmt.Sprintf("Upstream Files request failed (HTTP %d)", status))
		return
	}
	if content {
		for _, key := range []string{"Content-Type", "Content-Disposition", "Content-Length", "Content-Range", "Content-Encoding", "ETag", "Last-Modified", "Accept-Ranges"} {
			if v := resp.Header.Get(key); v != "" {
				c.Header(key, v)
			}
		}
		if c.Writer.Header().Get("Content-Type") == "" {
			c.Header("Content-Type", "application/octet-stream")
		}
		if c.Writer.Header().Get("Content-Disposition") == "" {
			c.Header("Content-Disposition", "attachment")
		}
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Content-Security-Policy", "sandbox")
		h.files.remember(c.Request.Context(), id, 0, binding, false)
		c.Status(status)
		if _, err := io.Copy(c.Writer, resp.Body); err != nil {
			log.Warn("Files: upstream content transfer interrupted")
		}
		return
	}
	// Only the metadata envelope is buffered; /content never passes through JSON.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxFileMetadataBytes+1))
	if err != nil || len(raw) > maxFileMetadataBytes {
		fileError(c, 502, "upstream_files_error", "Cannot read upstream file metadata")
		return
	}
	ctx := c.Request.Context()
	if c.Request.Method == http.MethodDelete && status == http.StatusNoContent {
		h.files.forget(ctx, id)
		c.JSON(200, gin.H{"object": "file", "deleted": true, "id": id})
		return
	}
	result := ojson.ParseBytes(raw)
	if !ojson.ValidBytes(raw) || !result.IsObject() {
		fileError(c, 502, "invalid_upstream_response", "The upstream returned invalid Files metadata")
		return
	}
	switch {
	case c.Request.Method == http.MethodDelete:
		if result.Get("id").String() != id || result.Get("deleted").Type != ojson.True {
			fileUnsupported(c, "upstream did not confirm deletion")
			return
		}
		h.files.forget(ctx, id)
	case c.Request.Method == http.MethodGet && id == "":
		data := result.Get("data")
		if !data.IsArray() {
			fileUnsupported(c, "upstream did not return an OpenAI files list")
			return
		}
		if binding.ChatGPT && result.Get("object").String() != "list" {
			fileUnsupported(c, "upstream did not return an OpenAI files list")
			return
		}
		data.ForEach(func(_, item ojson.Result) bool {
			h.files.remember(ctx, item.Get("id").String(), item.Get("expires_at").Int(), binding, false)
			return true
		})
	default:
		returned := result.Get("id").String()
		if (binding.ChatGPT && result.Get("object").String() != "file") || !validUpstreamFileID(returned) || (id != "" && returned != id) {
			fileUnsupported(c, "upstream did not return an OpenAI file object")
			return
		}
		h.files.remember(ctx, returned, result.Get("expires_at").Int(), binding, true)
	}
	c.Data(status, "application/json", raw)
}

func (h *OpenAIResponsesAPIHandler) forwardCodexDownload(c *gin.Context, client *http.Client, id string, binding fileBinding) bool {
	d, ok := h.files.downloads.Get(id)
	if !ok || !d.binding.sameRoute(binding) {
		return false
	}
	if !time.Now().Before(d.until) {
		h.files.downloads.Delete(id)
		return false
	}
	req, err := d.file.DownloadRequest(c.Request.Context())
	if err != nil {
		return false
	}
	for _, key := range []string{"Range", "If-Range", "If-None-Match", "If-Modified-Since"} {
		if value := c.GetHeader(key); value != "" {
			req.Header.Set(key, value)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		fileError(c, 502, "upstream_files_error", "Upstream file download failed")
		return true
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Warn("Files: closing upstream download failed")
		}
	}()
	h.forwardFileResponse(c, nil, resp, binding, id, true)
	return true
}
