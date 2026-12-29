package openai

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/codexvideo"
	log "github.com/sirupsen/logrus"
)

func readVideoView(c *gin.Context) (codexvideo.ViewRequest, bool) {
	var empty codexvideo.ViewRequest
	c.Header("Cache-Control", "no-store")
	if media, _, err := mime.ParseMediaType(c.GetHeader("Content-Type")); err != nil || media != "application/json" {
		fileError(c, 400, "invalid_video_view", "Expected application/json")
		return empty, false
	}
	const limit = 64 << 10
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, limit+1))
	if len(body) > limit {
		fileError(c, 413, "video_view_request_too_large", "Video view parameters exceed 64 KiB")
		return empty, false
	}
	if err != nil {
		fileError(c, 400, "invalid_video_view", "Cannot read video view parameters")
		return empty, false
	}
	params, err := codexvideo.ParseViewRequest(body)
	if err != nil {
		fileError(c, 400, "invalid_video_view", err.Error())
		return empty, false
	}
	return params, true
}

func codexFilesRemote(client *http.Client, up *http.Request) codexvideo.Remote {
	return codexvideo.Remote{
		Client:    client,
		Token:     strings.TrimPrefix(up.Header.Get("Authorization"), "Bearer "),
		AccountID: up.Header.Get("ChatGPT-Account-ID"),
	}
}

func videoViewUnsupported(c *gin.Context) {
	fileError(c, 501, "upstream_video_view_unsupported", "The bound upstream does not support video view")
}

func serveVideoView(c *gin.Context, client *http.Client, up *http.Request, binding fileBinding, id string, params codexvideo.ViewRequest) {
	var page *ojson.Doc
	var err error
	if binding.ChatGPT {
		page, err = codexFilesRemote(client, up).ViewMedia(up.Context(), id, params)
	} else {
		resp, errDo := client.Do(up)
		if errDo != nil {
			if up.Context().Err() == nil {
				fileError(c, 502, "upstream_video_view_error", "The upstream video view request failed")
			}
			return
		}
		defer func() {
			if errClose := resp.Body.Close(); errClose != nil {
				log.Warn("Files: closing upstream video response failed")
			}
		}()
		if resp.StatusCode != http.StatusOK {
			videoViewHTTPError(c, resp, id)
			return
		}
		if resp.ContentLength > codexvideo.MaxViewResponseBytes {
			err = codexvideo.ErrViewTooLarge
		} else if media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); media == "text/html" {
			err = codexvideo.ErrViewUnsupported
		} else {
			page, err = params.ReadPage(up.Context(), id, resp.Body, strings.TrimPrefix(up.Header.Get("Authorization"), "Bearer "))
		}
	}
	if up.Context().Err() != nil {
		return
	}
	if err != nil {
		switch {
		case errors.Is(err, codexvideo.ErrViewUnsupported):
			videoViewUnsupported(c)
		case errors.Is(err, codexvideo.ErrViewTooLarge):
			fileError(c, 502, "video_view_response_too_large", "Video view page is too large; request a smaller window or resolution")
		default:
			status := http.StatusBadGateway
			if e, ok := errors.AsType[interface {
				error
				StatusCode() int
			}](err); ok {
				status = e.StatusCode()
			}
			if status == http.StatusNotFound {
				fileError(c, status, "file_not_found", "The upstream file was not found")
			} else {
				fileError(c, status, "upstream_video_view_error", "The upstream video view failed or returned invalid media")
			}
		}
		return
	}
	c.Header("Content-Type", "application/json")
	if _, errWrite := page.WriteTo(c.Writer); errWrite != nil {
		log.Warn("Files: video response transfer interrupted")
	}
}

// Do not echo untrusted errors, redirects or response headers. An absent
// route is different from a missing file on an upstream that supports it.
func videoViewHTTPError(c *gin.Context, resp *http.Response, id string) {
	status := resp.StatusCode
	if status < 400 || status > 599 {
		fileError(c, 502, "upstream_video_view_error", "Unexpected upstream video view response")
		return
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	upstreamCode := ojson.GetBytesNoCopy(body, "error.code").Str
	// A generic router 404 (including "Cannot POST /v1/files/...") is
	// unsupported; a provider's explicit missing-file response is not.
	if status == http.StatusNotFound {
		message := strings.ToLower(string(body))
		if upstreamCode == "file_not_found" || upstreamCode == "invalid_file_id" ||
			strings.Contains(message, "file not found") || strings.Contains(message, "no such file") {
			fileError(c, status, "file_not_found", "The upstream file was not found")
			return
		}
		videoViewUnsupported(c)
		return
	}
	if status != 401 && status != 403 && status != 429 && (unsupportedFilesResponse(status, id, body) || upstreamCode == "upstream_video_view_unsupported") {
		videoViewUnsupported(c)
		return
	}
	code := "upstream_video_view_error"
	switch upstreamCode {
	case "file_project_changed", "file_credential_unavailable", "invalid_video_view", "video_view_response_too_large":
		code = upstreamCode
	}
	fileError(c, status, code, "The upstream video view request failed")
}
