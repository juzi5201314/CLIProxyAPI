package openai

import (
	"context"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/codexvideo"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
)

// The legacy hosted tool uses a finalized ChatGPT ID. All other video inputs,
// including native API-key requests, belong to the selected upstream verbatim.
func (h *OpenAIResponsesAPIHandler) handleVideo(c *gin.Context, ctx context.Context, body []byte) bool {
	id, matched, err := codexvideo.Reference(body)
	if !matched || err != nil {
		return false
	}
	model := ojson.GetBytesNoCopy(body, "model").String()
	c.Header("Content-Type", "application/json")
	ctx, cancel := h.GetContextWithCancel(h, c, ctx)
	stopKeepAlive := h.StartNonStreamingKeepAlive(c, ctx)
	res, failure := h.ExecuteProtocolWithAuthManager(codexvideo.WithRemoteFile(ctx, id), handlers.ProtocolExecutionRequest{
		EntryProtocol: h.HandlerType(), ExitProtocol: h.HandlerType(), ForcedProvider: "codex", Model: model, Body: body,
	})
	stopKeepAlive()
	if failure != nil {
		h.WriteErrorResponse(c, failure)
		cancel(failure.Error)
		return true
	}
	handlers.WriteUpstreamHeaders(c.Writer.Header(), res.Headers)
	_, _ = c.Writer.Write(res.Body)
	cancel()
	return true
}
