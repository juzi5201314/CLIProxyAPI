package openai

import (
	"bytes"
	"context"
	"errors"
	"net/http"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/interfaces"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// Only inspect protocol fields, never JSON embedded in text, tool arguments,
// metadata or schemas. Tool results can contain the same parts as messages.
func visitResponseFiles(body []byte, visit func(string)) {
	if !bytes.Contains(body, []byte("file_id")) && !bytes.Contains(body, []byte(`\u`)) {
		return
	}
	root := ojson.ParseBytes(body)
	part := func(item ojson.Result) {
		if id := item.Get("file_id"); id.Type == ojson.String && id.String() != "" {
			visit(id.String())
		}
	}
	parts := func(items ojson.Result) {
		if !items.IsArray() {
			return
		}
		items.ForEach(func(_, item ojson.Result) bool {
			part(item)
			return true
		})
	}
	input := root.Get("input")
	if input.IsArray() {
		input.ForEach(func(_, item ojson.Result) bool {
			part(item)
			parts(item.Get("content"))
			parts(item.Get("output"))
			return true
		})
	}
	for _, tool := range root.Get("tools").Array() {
		part(tool.Get("input_image_mask"))
		for _, id := range tool.Get("container.file_ids").Array() {
			if id.Type == ojson.String && id.String() != "" {
				visit(id.String())
			}
		}
	}
	for _, variable := range root.Get("prompt.variables").Map() {
		part(variable)
	}
}

type responseFiles struct {
	fileBinding
	present bool
}

func (files responseFiles) withContext(ctx context.Context) context.Context {
	if !files.present {
		return ctx
	}
	return handlers.WithPinnedAuthID(auth.WithFilesScope(ctx, files.FilesScope), files.AuthID)
}

func fileConflict() *interfaces.ErrorMessage {
	return &interfaces.ErrorMessage{StatusCode: http.StatusConflict, Error: errors.New("File references must use the same upstream credential and project as the request")}
}

func (h *OpenAIResponsesAPIHandler) responseFiles(ctx context.Context, headers http.Header, body []byte) (responseFiles, *interfaces.ErrorMessage) {
	var route responseFiles
	var failure *interfaces.ErrorMessage
	visitResponseFiles(body, func(id string) {
		if failure != nil {
			return
		}
		route.present = true
		binding, err := h.files.lookup(ctx, id)
		if err != nil {
			failure = &interfaces.ErrorMessage{StatusCode: 503, Error: errors.New("Cannot determine the file's upstream project")}
			return
		}
		if binding.AuthID == "" {
			return
		}
		if route.AuthID != "" && !route.fileBinding.sameRoute(binding) {
			failure = fileConflict()
			return
		}
		route.fileBinding = binding
	})
	if !route.present || failure != nil {
		return route, failure
	}
	scope, ok := route.requestScope(headers)
	if !ok {
		return route, fileConflict()
	}
	route.FilesScope = scope
	if route.AuthID != "" {
		if h.AuthManager == nil || h.AuthManager.HomeEnabled() {
			return route, fileConflict()
		}
		a, found := h.AuthManager.GetByID(route.AuthID)
		ctx = auth.WithCodexExtraUserAgentsIfUnset(ctx, h.codexExtraUserAgents())
		endpoint, available := auth.ResolveFilesEndpoint(ctx, a, headers)
		if !found || !available || !bindingFor(a, endpoint, scope).sameRoute(route.fileBinding) {
			return route, &interfaces.ErrorMessage{StatusCode: 409, Error: errors.New("The original upstream credential or project for this file is unavailable")}
		}
	}
	return route, nil
}
