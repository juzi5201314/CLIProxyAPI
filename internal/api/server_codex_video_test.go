package api

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/codexvideo"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	core "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

type videoRouteExecutor struct {
	codexSearchCaptureExecutor
	fileID   string
	selected string
	model    string
	delay    time.Duration
}

func (e *videoRouteExecutor) Execute(ctx context.Context, a *auth.Auth, req core.Request, _ core.Options) (core.Response, error) {
	e.model = req.Model
	e.selected = a.ID
	e.fileID = codexvideo.RemoteFileID(ctx)
	if e.delay > 0 {
		<-time.After(e.delay)
	}
	return core.Response{Payload: []byte(`{"id":"resp_1","object":"response","output":[]}`), Headers: http.Header{"Content-Type": {"text/event-stream"}, "X-Upstream": {"ok"}}}, nil
}

func TestVideoFileToResponses(t *testing.T) {
	cfg, err := config.ParseConfigBytes([]byte("config-version: 8\n"))
	if err != nil {
		t.Fatalf("v8 config: %v", err)
	}
	cfg.APIKeys = []string{"video-test-one", "video-test-two"}
	cfg.PassthroughHeaders = true
	cfg.NonStreamKeepAliveInterval = 1
	s := newTestServerWithConfig(t, cfg)
	exec := new(videoRouteExecutor)
	s.handlers.AuthManager.RegisterExecutor(exec)
	a := &auth.Auth{ID: "video-route-test", Provider: "codex", Status: auth.StatusActive, Metadata: map[string]any{"access_token": "fixture", "account_id": "fixture"}}
	key := &auth.Auth{ID: "video-api-key", Provider: "codex", Status: auth.StatusActive, Attributes: map[string]string{"api_key": "fixture", "priority": "100"}}
	if _, err := s.handlers.AuthManager.Register(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	registry.GetGlobalRegistry().RegisterClient(key.ID, "codex", []*registry.ModelInfo{{ID: "gpt-6.3-astra"}})
	t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(key.ID) })
	if _, err := s.handlers.AuthManager.Register(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	registry.GetGlobalRegistry().RegisterClient(a.ID, "codex", []*registry.ModelInfo{{ID: "gpt-6.3-astra"}})
	t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(a.ID) })
	var uploaded []byte
	var deleted bool
	s.handlers.AuthManager.SetRoundTripperProvider(filesTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method == "GET" && r.URL.Host == "media.blob.core.windows.net" {
			if r.Header.Get("Authorization") != "" || r.Header.Get("ChatGPT-Account-ID") != "" || r.URL.Path != "/download" || r.URL.Query().Get("sig") != "secret" {
				t.Error("wrong signed content request")
			}
			return fileReply(200, string(uploaded)), nil
		}
		if r.Method == "PUT" {
			if r.Header.Get("Authorization") != "" || r.Header.Get("ChatGPT-Account-ID") != "" || r.URL.Host != "media.blob.core.windows.net" {
				t.Fatal("credentials on blob request")
			}
			uploaded, err = io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			return fileReply(201, ""), nil
		}
		if r.URL.Host != "chatgpt.com" || r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("ChatGPT-Account-ID") != "fixture" {
			t.Fatal("wrong OAuth upload target")
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /backend-api/files":
			body, errRead := io.ReadAll(r.Body)
			if errRead != nil || ojson.GetBytesNoCopy(body, "use_case").String() != "codex" || ojson.GetBytesNoCopy(body, "file_name").String() != "test.mp4" {
				t.Fatalf("unexpected file creation: %s", body)
			}
			return fileReply(200, `{"file_id":"file_control","upload_url":"https://media.blob.core.windows.net/video?sig=secret"}`), nil
		case "POST /backend-api/files/file_control/uploaded":
			return fileReply(200, `{"status":"success","download_url":"https://media.blob.core.windows.net/download?sig=secret"}`), nil
		case "GET /backend-api/files/file_control/content":
			return fileReply(404, `{"detail":"Not Found"}`), nil
		case "DELETE /backend-api/files/file_control":
			deleted = true
			return fileReply(200, `{"object":"file","deleted":true,"id":"file_control"}`), nil
		}
		t.Fatalf("unexpected upstream request: %s", r.URL.Path)
		return nil, nil
	}))
	request := func(method, path, key, mime string, body io.Reader, code int) string {
		req := httptest.NewRequest(method, path, body)
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", mime)
		w := httptest.NewRecorder()
		req.Header.Set("X-CPA-Files-Auth-Kind", "oauth")
		s.engine.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("%s %s: want %d got %d: %s", method, path, code, w.Code, w.Body.String())
		}
		if path == "/v1/responses" && code == http.StatusOK && (w.Header().Get("Content-Type") != "application/json" || w.Header().Get("X-Upstream") != "ok") {
			t.Fatalf("unexpected non-streaming response headers: %v", w.Header())
		}
		return w.Body.String()
	}
	var b bytes.Buffer
	form := multipart.NewWriter(&b)
	if err := form.WriteField("purpose", "user_data"); err != nil {
		t.Fatal(err)
	}
	file, err := form.CreateFormFile("file", "test.mp4")
	if err != nil {
		t.Fatal(err)
	}
	// Minimal ISO BMFF fixture with one video track.
	box := func(name, body string) string {
		return string([]byte{0, 0, 0, byte(len(body) + 8)}) + name + body
	}
	handler := box("hdlr", strings.Repeat("\x00", 8)+"vide")
	media := []byte(box("ftyp", "isom\x00\x00\x02\x00isommp42") + box("moov", box("trak", box("mdia", handler))) + box("mdat", "X"))
	if _, err := file.Write(media); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	owner, other := cfg.APIKeys[0], cfg.APIKeys[1]
	request("POST", "/v1/files", "not-authorized", form.FormDataContentType(), bytes.NewReader(b.Bytes()), 401)
	upload := request("POST", "/v1/files", owner, form.FormDataContentType(), &b, 200)
	id := ojson.Get(upload, "id").String()
	if id != "file_control" || strings.Contains(upload, "secret") {
		t.Fatal(upload)
	}
	if got := request("GET", "/v1/files/"+id+"/content", other, "", nil, 200); !bytes.Equal([]byte(got), media) {
		t.Fatal("upstream content was not returned")
	}
	prompt := `{"model":"gpt-6.3-astra","tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":"` + id + `"},{"type":"input_text","text":"What changes?"}]}]}`
	request("POST", "/v1/responses", other, "application/json", strings.NewReader(prompt), 200)
	request("POST", "/v1/responses", owner, "application/json", strings.NewReader(prompt), 200)
	const suffixed = "gpt-6.3-astra(high)"
	request("POST", "/v1/responses", owner, "application/json", strings.NewReader(strings.Replace(prompt, "gpt-6.3-astra", suffixed, 1)), 200)
	if exec.model != suffixed {
		t.Fatalf("lost model suffix: %q", exec.model)
	}
	if exec.selected != a.ID {
		t.Fatalf("video routed to %s", exec.selected)
	}
	if !bytes.Equal(uploaded, media) || exec.fileID != id {
		t.Fatal("selected executor did not reuse the uploaded file")
	}
	synctest.Test(t, func(t *testing.T) {
		exec.delay = 2200 * time.Millisecond
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(prompt))
		req.Header.Set("Authorization", "Bearer "+owner)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.engine.ServeHTTP(w, req)
		if w.Code != http.StatusOK || !w.Flushed || !strings.HasPrefix(w.Body.String(), "\n\n") || !ojson.ValidBytes(w.Body.Bytes()) || w.Result().Header.Get("Content-Type") != "application/json" {
			t.Fatalf("missing JSON keepalive: status=%d flushed=%t body=%q", w.Code, w.Flushed, w.Body.String())
		}
	})
	request("DELETE", "/v1/files/"+id, owner, "", nil, 200)
	if !deleted {
		t.Fatal("delete did not reach upstream")
	}
}
