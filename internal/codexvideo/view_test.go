package codexvideo

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
)

func TestViewRequestValidation(t *testing.T) {
	for _, body := range []string{
		``, `[]`, `null`, `{} {}`, `{"source_ref":"sediment://file_x"}`, `{"url":"https://other.invalid/"}`,
		`{"start":null}`, `{"start":-1}`, `{"start":1,"end":1}`, `{"end":0}`, `{"end":1e999}`,
		`{"fps":0}`, `{"fps":60.01}`, `{"fps":"1"}`, `{"fps":2,"\u0066ps":5}`,
		`{"resolution":0}`, `{"resolution":2049}`, `{"resolution":1.5}`, `{"resolution":"720"}`,
		`{"resolution":{"width":1}}`, `{"resolution":{"width":1,"height":2049}}`,
		`{"resolution":{"height":1,"width":2,"url":"http://other.invalid"}}`,
		`{"resolution":{"width":1,"height":1,"width":2}}`, `{"modalities":null}`, `{"modalities":"audio"}`,
		`{"modalities":["video"]}`, `{"modalities":["frames","frames"]}`, `{"modalities":[false]}`,
		`{"cursor":""}`, `{"cursor":"https://other.invalid"}`, `{"cursor":{"file_id":"other"}}`,
	} {
		if _, err := ParseViewRequest([]byte(body)); err == nil {
			t.Errorf("accepted %q", body)
		}
	}
}

func TestViewMediaOrderedSSE(t *testing.T) {
	transport := &fakeTransport{}
	transport.handle = mcpHandler(t, func() *http.Response {
		return response(200, "text/event-stream", "event: message\ndata: "+`{"jsonrpc":"2.0","id":1,"result":{"content":[`+imageBlocks(14)+`,{"type":"audio","mime_type":"audio/wav","data":"data:audio/wav;base64,YXVkaW8=","start_seconds":6.25}],"_meta":{"token":"hidden"}}}`+"\n\n")
	})
	request, err := ParseViewRequest([]byte(`{"start":4.5,"fps":60,"resolution":{"width":2048,"height":900},"modalities":["frames","audio"]}`))
	if err != nil {
		t.Fatal(err)
	}
	remote := newRemote(transport)
	if _, err := remote.ViewMedia(t.Context(), "https://other.invalid", request); err == nil || len(transport.all()) != 0 {
		t.Fatal("invalid sediment source reached MCP")
	}
	out, err := remote.ViewMedia(t.Context(), "file_real", request)
	if err != nil {
		t.Fatal(err)
	}
	body := out.String()
	got := ojson.Parse(body)
	if got.Get("file_id").String() != "file_real" || got.Get("content.#").Int() != 16 || got.Get("content.14.data").String() != frameData(13) || got.Get("content.14.timestamp_seconds").Exists() || got.Get("next_cursor").Raw != "null" {
		t.Fatalf("lost frames, cursor or synthesized timing: %s", body)
	}
	if got.Get("content.15.start_seconds").Float() != 6.25 || got.Get("content.15.mimeType").String() != "audio/wav" || got.Get("content.15.data").String() != "YXVkaW8=" || strings.Contains(body, "hidden") {
		t.Fatalf("unexpected audio or private data: %s", body)
	}
	assertJSONEqual(t, "arguments", ojson.Get(transport.all()[2].Body, "params.arguments").Raw, `{"source_ref":"sediment://file_real","start":4.5,"fps":60,"resolution":{"width":2048,"height":900},"modalities":["frames","audio"]}`)
}

func TestViewMediaRejectsInvalidResults(t *testing.T) {
	request, err := ParseViewRequest([]byte(`{"modalities":["frames","audio"]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range []string{
		`{"content":[{"type":"text","text":"only analysis"}]}`,
		`{"content":[{"type":"resource_link","uri":"https://other.invalid?sig=hidden"}]}`,
		`{"content":[{"type":"image","data":"???","mimeType":"image/jpeg"}]}`,
		`{"content":[{"type":"audio","data":"YQ==","mimeType":"text/html"}]}`,
		`{"content":[{"type":"audio","data":"https://other.invalid"}]}`,
		`{"content":[{"type":"image","data":"YQ==","mimeType":"image/png"},{"type":"audio","data":""}]}`,
		`{"isError":true,"content":[{"type":"text","text":"hidden"}]}`,
	} {
		transport := &fakeTransport{}
		transport.handle = mcpHandler(t, func() *http.Response {
			return response(200, "application/json", `{"jsonrpc":"2.0","id":1,"result":`+result+`}`)
		})
		if _, errView := newRemote(transport).ViewMedia(t.Context(), "file_test", request); errView == nil || strings.Contains(errView.Error(), "hidden") {
			t.Errorf("unexpected error %v for %s", errView, result)
		}
	}
}

func TestViewMediaUnavailableTool(t *testing.T) {
	request, err := ParseViewRequest([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range []string{
		`{"id":1,"error":{"code":-32601,"message":"Method not found"}}`,
		`{"id":1,"error":{"code":-32602,"message":"Unknown tool: video_understanding.video_view"}}`,
		`{"id":1,"result":{"isError":true,"content":[{"type":"text","text":"Tool not found"}]}}`,
	} {
		transport := &fakeTransport{}
		transport.handle = mcpHandler(t, func() *http.Response { return response(200, "application/json", msg) })
		if _, errView := newRemote(transport).ViewMedia(t.Context(), "file_abc", request); !errors.Is(errView, ErrViewUnsupported) {
			t.Errorf("missing tool: %v", errView)
		}
	}
}

func TestViewToolFailureStatus(t *testing.T) {
	req, err := ParseViewRequest([]byte(`{"modalities":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		result string
		status int
	}{
		{`{"isError":true,"content":[{"type":"text","text":"video_view: source not found"}]}`, 404},
		{`{"isError":true,"_meta":{"mcp/www_authenticate":"private"},"content":[]}`, 401},
		{`{"isError":true,"content":[{"type":"text","text":"Permission denied"}]}`, 403},
	} {
		_, errView := req.page(t.Context(), "file_test", []byte(tc.result))
		status, ok := errors.AsType[upstreamStatus](errView)
		if !ok || status.StatusCode() != tc.status || strings.Contains(errView.Error(), "private") {
			t.Errorf("status: %v", errView)
		}
	}
}

func TestViewRelayProtectsSecretsAndKeepsTiming(t *testing.T) {
	req, err := ParseViewRequest([]byte(`{"modalities":["frames","audio"]}`))
	if err != nil {
		t.Fatal(err)
	}
	const raw = `{
	  "file_id":"file_test",
	  "content":[
	    {"type":"text","text":"{\"metadata\":{\"duration_seconds\":3,\"token\":\"hidden\"},\"next_cursor\":\"page2\"}"},
	    {"type":"text","text":"Download at https://host.invalid/secret?sig=hidden"},
	    {"type":"text","text":"Bearer hidden"},
	    {"type":"image","data":"QQ==","_meta":{"timestamp_seconds":0,"access_token":"hidden"}},
	    {"type":"audio","data":"YXVkaW8=","mimeType":"audio/wav","metadata":{"channels":2,"secret":"hidden"}}
	  ],
	  "_meta":{"authorization":"hidden"},"download_url":"https://private.invalid?sig=hidden"
	}`
	out, err := req.ReadPage(t.Context(), "file_test", strings.NewReader(raw), "upstream-credential")
	if err != nil {
		t.Fatal(err)
	}
	body := out.String()
	if strings.Contains(body, "hidden") || strings.Contains(body, "https:") || out.Get("content.3._meta.timestamp_seconds").Raw != "0" || out.Get("content.3.mimeType").Exists() || out.Get("content.4.metadata.channels").Int() != 2 || out.Get("metadata.duration_seconds").Int() != 3 || out.Get("next_cursor").String() != "page2" {
		t.Fatalf("lost timing or exposed private fields: %s", body)
	}
}

func TestViewEnforcesByteLimitWithoutTruncation(t *testing.T) {
	for _, size := range []int64{4, 5} {
		r := &limitedReader{r: strings.NewReader("12345"), remaining: size}
		got, err := io.ReadAll(r)
		if size == 5 && (err != nil || string(got) != "12345") || size == 4 && !errors.Is(err, ErrViewTooLarge) {
			t.Fatalf("limit %d: got %q, %v", size, got, err)
		}
	}
}
