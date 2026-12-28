package openai

import (
	"net/http"
	"slices"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestResponseFilesRecognizesOnlyProtocolReferences(t *testing.T) {
	body := []byte(`{
		"input":[{"type":"function_call_output","output":[{"type":"input_audio","file_id":"audio"}]},
		{"role":"user","content":[{"type":"input_file","file_id":"document"},{"type":"input_text","text":"file_id"}]}],
		"metadata":{"file_id":"not-a-file"},
		"tools":[{"type":"code_interpreter","container":{"file_ids":["script"]}},{"type":"image_generation","input_image_mask":{"file_id":"mask"}}],
		"prompt":{"variables":{"file":{"type":"input_file","file_id":"prompt"}}}
	}`)
	var ids []string
	visitResponseFiles(body, func(id string) { ids = append(ids, id) })
	if !slices.Equal(ids, []string{"audio", "document", "script", "mask", "prompt"}) {
		t.Fatalf("file references: %v", ids)
	}
	h := &OpenAIResponsesAPIHandler{files: newFileBindings()}
	for _, id := range []string{"audio", "document"} {
		h.files.remember(t.Context(), id, 0, fileBinding{FilesScope: auth.FilesScope{AuthID: id}, Target: id}, false)
	}
	_, failure := h.responseFiles(t.Context(), nil, body)
	if failure == nil || failure.StatusCode != http.StatusConflict {
		t.Fatal("mixed credentials must fail before execution")
	}
}
