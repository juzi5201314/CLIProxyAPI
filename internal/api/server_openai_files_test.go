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

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/codexvideo"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/watcher/synthesizer"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	core "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

type filesTransport func(*http.Request) (*http.Response, error)

func (f filesTransport) RoundTripperFor(*auth.Auth) http.RoundTripper        { return f }
func (f filesTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func fileReply(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": {"application/json"}}}
}

func testFileUpload(t *testing.T, name string, data []byte, fields map[string]string) *http.Request {
	t.Helper()
	var b bytes.Buffer
	form := multipart.NewWriter(&b)
	part, err := form.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(data); err != nil {
		t.Fatal(err)
	}
	for key, value := range fields {
		if err = form.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/files", &b)
	req.Header.Set("Content-Type", form.FormDataContentType())
	return req
}

func testFileRequest(t *testing.T, s *Server, req *http.Request, key string, code int) *httptest.ResponseRecorder {
	t.Helper()
	req.Header.Set("Authorization", "Bearer "+key)
	w := httptest.NewRecorder()
	s.engine.ServeHTTP(w, req)
	if w.Code != code {
		t.Fatalf("%s %s: want %d got %d: %s", req.Method, req.URL, code, w.Code, w.Body.String())
	}
	return w
}

type fileResponseExecutor struct {
	codexSearchCaptureExecutor
	selected string
	payload  []byte
}

func (e *fileResponseExecutor) Execute(_ context.Context, a *auth.Auth, req core.Request, _ core.Options) (core.Response, error) {
	e.selected, e.payload = a.ID, req.Payload
	return core.Response{Payload: []byte(`{"id":"resp_files","object":"response","output":[]}`)}, nil
}

func TestOpenAIFilesProviderPurposeOverride(t *testing.T) {
	cfg, err := config.ParseConfigBytes([]byte(`config-version: 8
access:
  api-keys: [client]
api-keys:
  codex:
    - base-url: https://codex.invalid/v1
      keys:
        - api-key: key-one
          force-file-purpose-user-data: true
  openai-compatibility:
    - name: enabled
      base-url: https://enabled.invalid/v1
      force-file-purpose-user-data: true
      keys: [{api-key: key-two}]
    - name: passthrough
      base-url: https://passthrough.invalid/v1
      keys: [{api-key: key-three}]
`))
	if err != nil {
		t.Fatal(err)
	}
	s := newTestServerWithConfig(t, cfg)
	manager := s.handlers.AuthManager
	manager.RegisterExecutor(new(fileResponseExecutor))
	auths, err := synthesizer.NewConfigSynthesizer().Synthesize(&synthesizer.SynthesisContext{Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range auths {
		if a.Provider != "codex" {
			manager.RegisterExecutor(executor.NewOpenAICompatExecutor(a.Provider, cfg))
		}
		if _, errRegister := manager.Register(t.Context(), a); errRegister != nil {
			t.Fatal(errRegister)
		}
	}
	data := bytes.Repeat([]byte("\x00\xffpurpose=batch\r\n"), 1<<16)
	for _, tc := range []struct{ provider, purpose, want string }{
		{"codex", "assistants", "user_data"},
		{"enabled", "", "user_data"},
		{"passthrough", "batch", "batch"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			fields := map[string]string{"expires_after[anchor]": "created_at", "expires_after[seconds]": "3600"}
			if tc.purpose != "" {
				fields["purpose"] = tc.purpose
			}
			req := testFileUpload(t, "clip.wav", data, fields)
			req.Header.Set("X-CPA-Files-Provider", tc.provider)
			manager.SetRoundTripperProvider(filesTransport(func(up *http.Request) (*http.Response, error) {
				if up.URL.Host != tc.provider+".invalid" {
					t.Fatalf("wrong upstream %s", up.URL.Host)
				}
				raw, errRead := io.ReadAll(up.Body)
				if errRead != nil || int64(len(raw)) != up.ContentLength {
					t.Fatalf("invalid multipart length: %d, want %d; %v", len(raw), up.ContentLength, errRead)
				}
				up.Body = io.NopCloser(bytes.NewReader(raw))
				if errForm := up.ParseMultipartForm(2 << 20); errForm != nil {
					t.Fatal(errForm)
				}
				if purposes := up.MultipartForm.Value["purpose"]; len(purposes) != 1 || purposes[0] != tc.want {
					t.Fatalf("purpose=%q want %q", purposes, tc.want)
				}
				f, part, errFile := up.FormFile("file")
				if errFile != nil {
					t.Fatal(errFile)
				}
				content, errContent := io.ReadAll(f)
				_ = f.Close()
				if errContent != nil || !bytes.Equal(content, data) || part.Filename != "clip.wav" || part.Header.Get("Content-Type") != "application/octet-stream" || up.FormValue("expires_after[seconds]") != "3600" || up.FormValue("expires_after[anchor]") != "created_at" {
					t.Fatal("upload fields or binary content changed")
				}
				return fileReply(200, `{"object":"file","id":"file-`+tc.provider+`"}`), nil
			}))
			testFileRequest(t, s, req, "client", 200)
		})
	}
}

func TestOpenAIFilesSharedProjectAndResponses(t *testing.T) {
	cfg := &config.Config{SDKConfig: config.SDKConfig{APIKeys: []string{"client1", "client2"}}}
	s := newTestServerWithConfig(t, cfg)
	exec := new(fileResponseExecutor)
	manager := s.handlers.AuthManager
	manager.RegisterExecutor(exec)
	const model = "files-route-model"
	register := func(id, priority string) {
		a := &auth.Auth{ID: id, Provider: "codex", Status: auth.StatusActive, Attributes: map[string]string{"api_key": "secret-" + id, "base_url": "https://files.example.test/custom/v1", "priority": priority}}
		if _, err := manager.Register(t.Context(), a); err != nil {
			t.Fatal(err)
		}
		registry.GetGlobalRegistry().RegisterClient(id, "codex", []*registry.ModelInfo{{ID: model}})
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(id) })
	}
	register("first", "1")
	const data = "RIFF\x00\xff\n"
	const file = `{"object":"file","id":"file-audio","purpose":"user_data","filename":"clip.wav","bytes":7,"created_at":10,"status":"processed"}`
	var calls []string
	manager.SetRoundTripperProvider(filesTransport(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Authorization") != "Bearer secret-first" || req.Header.Get("X-CPA-Files-Provider") != "" || req.Header.Get("Cookie") != "" || req.URL.Host != "files.example.test" {
			t.Fatalf("unexpected file target or leaked header: %s", req.URL.Host)
		}
		path := req.Method + " " + req.URL.RequestURI()
		calls = append(calls, path)
		switch path {
		case "POST /custom/v1/files":
			if err := req.ParseMultipartForm(1024); err != nil {
				t.Fatal(err)
			}
			f, header, err := req.FormFile("file")
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(f)
			_ = f.Close()
			if err != nil || string(b) != data || header.Filename != "clip.wav" || req.FormValue("purpose") != "user_data" || req.FormValue("expires_after[seconds]") != "7200" {
				t.Fatal("upload altered")
			}
			return fileReply(200, file), nil
		case "GET /custom/v1/files?limit=2&order=asc&purpose=user_data":
			return fileReply(200, `{"object":"list","data":[`+file+`,{"object":"file","id":"file-other"}],"has_more":false}`), nil
		case "GET /custom/v1/files?after=file-other&limit=1":
			return fileReply(200, `{"object":"list","data":[],"has_more":false}`), nil
		case "GET /custom/v1/files/file-audio":
			return fileReply(200, file), nil
		case "GET /custom/v1/files/file-other/content":
			res := fileReply(200, data)
			res.Header.Set("Content-Type", "audio/wav")
			res.Header.Set("Content-Disposition", `attachment; filename="clip.wav"`)
			res.Header.Set("Set-Cookie", "sensitive")
			return res, nil
		case "DELETE /custom/v1/files/file-audio":
			return fileReply(200, `{"id":"file-audio","object":"file","deleted":true}`), nil
		default:
			t.Fatalf("unexpected request %s", path)
			return nil, nil
		}
	}))
	upload := testFileUpload(t, "clip.wav", []byte(data), map[string]string{"purpose": "user_data", "expires_after[anchor]": "created_at", "expires_after[seconds]": "7200"})
	upload.Header.Set("Cookie", "secret")
	upload.Header.Set("X-CPA-Files-Provider", "codex")
	if got := testFileRequest(t, s, upload, "client1", 200).Body.String(); got != file {
		t.Fatalf("wrong upload: %s", got)
	}
	testFileRequest(t, s, httptest.NewRequest("GET", "/v1/files?limit=2&purpose=user_data&order=asc&key=client2", nil), "client2", 200)
	register("second", "50")
	testFileRequest(t, s, httptest.NewRequest("GET", "/v1/files?after=file-other&limit=1", nil), "client2", 200)
	testFileRequest(t, s, httptest.NewRequest("GET", "/v1/files/file-audio", nil), "client2", 200)
	content := testFileRequest(t, s, httptest.NewRequest("GET", "/v1/files/file-other/content", nil), "client2", 200)
	if content.Body.String() != data || content.Header().Get("Content-Type") != "audio/wav" || content.Header().Get("Content-Disposition") == "" || content.Header().Get("Set-Cookie") != "" {
		t.Fatal("incorrect binary response or headers")
	}
	for _, kind := range []string{"input_audio", "input_file", "input_image", "input_video_reference"} {
		body := `{"model":"` + model + `","input":[{"role":"user","content":[{"type":"` + kind + `","file_id":"file-audio"}]}]}`
		req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		testFileRequest(t, s, req, "client2", 200)
		if exec.selected != "first" || ojson.GetBytesNoCopy(exec.payload, "input.0.content.0.file_id").String() != "file-audio" {
			t.Fatalf("lost file binding for %s: %s %s", kind, exec.selected, exec.payload)
		}
	}
	testFileRequest(t, s, httptest.NewRequest("DELETE", "/v1/files/file-audio", nil), "client2", 200)
	if len(calls) != 6 {
		t.Fatalf("calls: %v", calls)
	}
}

func TestOpenAIFilesUpstreamErrors(t *testing.T) {
	s := newTestServerWithConfig(t, &config.Config{SDKConfig: config.SDKConfig{APIKeys: []string{"client"}}})
	m := s.handlers.AuthManager
	m.RegisterExecutor(new(fileResponseExecutor))
	if _, err := m.Register(t.Context(), &auth.Auth{ID: "upstream", Provider: "codex", Status: auth.StatusActive, Attributes: map[string]string{"api_key": "upstream-secret", "base_url": "https://files.invalid/v1"}}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	m.SetRoundTripperProvider(filesTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		switch req.URL.Path {
		case "/v1/files":
			return fileReply(404, `404 page not found`), nil
		case "/v1/files/file-missing":
			return fileReply(404, `{"error":{"code":"file_not_found","message":"No such File object"}}`), nil
		case "/v1/files/file-limited":
			return fileReply(429, `{"error":{"code":"rate_limit_exceeded"}}`), nil
		case "/v1/files/file-redirect/content":
			res := fileReply(302, "")
			res.Header.Set("Location", "https://outside.invalid/signed?sig=secret")
			return res, nil
		default:
			t.Fatalf("unexpected path %s", req.URL.Path)
			return nil, nil
		}
	}))
	testFileRequest(t, s, httptest.NewRequest("GET", "/v1/files", nil), "invalid", 401)
	for _, tc := range []struct {
		path   string
		status int
		code   string
	}{{"", 501, "upstream_files_unsupported"}, {"/file-missing", 404, "file_not_found"}, {"/file-limited", 429, "rate_limit_exceeded"}, {"/file-redirect/content", 502, "upstream_files_redirect"}} {
		w := testFileRequest(t, s, httptest.NewRequest("GET", "/v1/files"+tc.path, nil), "client", tc.status)
		if got := ojson.Get(w.Body.String(), "error.code").String(); got != tc.code {
			t.Fatalf("code %s, want %s", got, tc.code)
		}
	}
	if calls != 4 {
		t.Fatalf("requests were retried or not forwarded: %d", calls)
	}
}

func TestOpenAIFilesUnavailableProviderAndOAuthPurpose(t *testing.T) {
	s := newTestServerWithConfig(t, &config.Config{SDKConfig: config.SDKConfig{APIKeys: []string{"client"}}})
	m := s.handlers.AuthManager
	m.RegisterExecutor(new(fileResponseExecutor))
	for _, a := range []*auth.Auth{
		{ID: "files-unsupported", Provider: "claude", Status: auth.StatusActive, Attributes: map[string]string{"api_key": "unsupported"}},
		{ID: "files-oa", Provider: "codex", Status: auth.StatusActive, Metadata: map[string]any{"access_token": "secret", "account_id": "account"}},
	} {
		if _, err := m.Register(t.Context(), a); err != nil {
			t.Fatal(err)
		}
	}
	m.SetRoundTripperProvider(filesTransport(func(r *http.Request) (*http.Response, error) {
		t.Error("unsupported operation reached upstream")
		return fileReply(500, ""), nil
	}))
	unavailable := httptest.NewRequest("GET", "/v1/files", nil)
	unavailable.Header.Set("X-CPA-Files-Provider", "claude")
	for _, req := range []*http.Request{unavailable, testFileUpload(t, "batch.jsonl", []byte("{}"), map[string]string{"purpose": "batch"})} {
		w := testFileRequest(t, s, req, "client", 501)
		if ojson.GetBytesNoCopy(w.Body.Bytes(), "error.code").String() != "upstream_files_unsupported" {
			t.Fatal(w.Body.String())
		}
	}
}

func TestOpenAIFilesNativeCompatResponses(t *testing.T) {
	const model = "files-native-test"
	cfg := &config.Config{SDKConfig: config.SDKConfig{APIKeys: []string{"client"}}}
	cfg.Payload.Override = []config.PayloadRule{{Models: []config.PayloadModelRule{{Name: model}}, Params: map[string]any{"metadata.final": "applied"}}}
	cfg.Payload.Filter = []config.PayloadFilterRule{{Models: []config.PayloadModelRule{{Name: model}}, Params: []string{"metadata.drop"}}}
	s := newTestServerWithConfig(t, cfg)
	m := s.handlers.AuthManager
	provider := util.OpenAICompatibleProviderKey("sample")
	m.RegisterExecutor(executor.NewOpenAICompatExecutor(provider, cfg))
	for _, id := range []string{"files-account-one", "files-account-two"} {
		a := &auth.Auth{ID: id, Provider: provider, Status: auth.StatusActive, Attributes: map[string]string{"api_key": id, "base_url": "https://example.invalid/v1", "compat_name": "sample", "provider_key": "sample"}}
		if _, err := m.Register(t.Context(), a); err != nil {
			t.Fatal(err)
		}
		registry.GetGlobalRegistry().RegisterClient(id, provider, []*registry.ModelInfo{{ID: model}})
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(id) })
	}
	var token string
	m.SetRoundTripperProvider(filesTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("OpenAI-Project") != "proj-files" {
			t.Error("missing project")
		}
		if r.URL.Path == "/v1/files" {
			token = r.Header.Get("Authorization")
			if !strings.HasPrefix(token, "Bearer files-account-") {
				t.Errorf("invalid upstream credential")
			}
			return fileReply(200, `{"object":"file","id":"file-doc","filename":"file.pdf"}`), nil
		}
		if token == "" || token != r.Header.Get("Authorization") || r.URL.Path != "/v1/responses" {
			t.Errorf("changed upstream or endpoint: %s", r.URL.Path)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		root := ojson.ParseBytes(body)
		if root.Get("input.0.content.0.file_id").String() != "file-doc" || root.Get("stream_options.include_usage").Exists() || root.Get("metadata.final").String() != "applied" || root.Get("metadata.drop").Exists() {
			t.Errorf("altered file or skipped final payload rules: %s", body)
		}
		const response = `{"object":"response","id":"resp_abc","output":[],"status":"completed","usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`
		if root.Get("stream").Bool() {
			res := fileReply(200, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":"+response+"}\n\n")
			res.Header.Set("Content-Type", "text/event-stream")
			return res, nil
		}
		return fileReply(200, response), nil
	}))
	upload := testFileUpload(t, "file.pdf", []byte("pdf"), map[string]string{"purpose": "user_data"})
	upload.Header.Set("OpenAI-Project", "proj-files")
	upload.Header.Set("X-CPA-Files-Provider", "sample")
	testFileRequest(t, s, upload, "client", 200)
	for _, stream := range []string{"true", "false"} {
		body := `{"model":"` + model + `","stream":` + stream + `,"input":[{"role":"user","content":[{"type":"input_file","file_id":"file-doc"}]}],"metadata":{"drop":"value"}}`
		post := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
		post.Header.Set("Content-Type", "application/json")
		w := testFileRequest(t, s, post, "client", 200)
		if !strings.Contains(w.Body.String(), "resp_abc") || strings.Contains(w.Body.String(), "response.failed") {
			t.Fatalf("wrong response: %s", w.Body.String())
		}
	}
	conflict := httptest.NewRequest("DELETE", "/v1/files/file-doc", nil)
	conflict.Header.Set("OpenAI-Project", "proj-other")
	testFileRequest(t, s, conflict, "client", 409)
}

func TestCodexAPIKeyVideoReadUsesNativeResponses(t *testing.T) {
	const model = "files-video-test"
	cfg := &config.Config{SDKConfig: config.SDKConfig{APIKeys: []string{"client"}}}
	cfg.Payload.Override = []config.PayloadRule{{Models: []config.PayloadModelRule{{Name: model}}, Params: map[string]any{"metadata.final": "applied"}}}
	cfg.Payload.Filter = []config.PayloadFilterRule{{Models: []config.PayloadModelRule{{Name: model}}, Params: []string{"metadata.drop"}}}
	s := newTestServerWithConfig(t, cfg)
	m := s.handlers.AuthManager
	m.RegisterExecutor(executor.NewCodexAutoExecutor(cfg))
	a := &auth.Auth{ID: "video-key", Provider: "codex", Status: auth.StatusActive, Attributes: map[string]string{"api_key": "video-secret", "base_url": "https://video.invalid/v1"}}
	if _, err := m.Register(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	registry.GetGlobalRegistry().RegisterClient(a.ID, a.Provider, []*registry.ModelInfo{{ID: model}})
	t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(a.ID) })
	m.SetRoundTripperProvider(filesTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "video.invalid" || r.Header.Get("Authorization") != "Bearer video-secret" || r.Header.Get("OpenAI-Project") != "proj-video" {
			t.Error("video request lost the upload credential or project")
		}
		if r.URL.Path == "/v1/files" {
			return fileReply(200, `{"object":"file","id":"file-video","filename":"clip.mp4"}`), nil
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" || r.Header.Get("Accept") != "application/json" {
			t.Errorf("expected JSON POST /v1/responses, got %s %s Accept=%q", r.Method, r.URL.Path, r.Header.Get("Accept"))
		}
		if id, matched, err := codexvideo.Reference(body); !matched || err != nil || id != "file-video" {
			t.Errorf("invalid upstream video request: %s (%v)", body, err)
		}
		root := ojson.ParseBytes(body)
		if root.Get("stream").Type != ojson.False || root.Get("store").Type != ojson.False || root.Get("model").String() != model {
			t.Errorf("changed video request options: %s", body)
		}
		if root.Get("input.0.content.1.text").String() != "What changes?" || root.Get("metadata.final").String() != "applied" || root.Get("metadata.drop").Exists() {
			t.Errorf("changed prompt or skipped payload rules: %s", body)
		}
		return fileReply(200, `{"object":"response","id":"resp_video","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Door opened"}]}],"usage":{"input_tokens":5,"output_tokens":2,"total_tokens":7}}`), nil
	}))
	upload := testFileUpload(t, "clip.mp4", []byte("video"), map[string]string{"purpose": "user_data"})
	upload.Header.Set("OpenAI-Project", "proj-video")
	upload.Header.Set("X-CPA-Files-Model", model)
	testFileRequest(t, s, upload, "client", 200)
	body := `{"model":"` + model + `","stream":false,"store":false,"tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":"file-video"},{"type":"input_text","text":"What changes?"}]}],"metadata":{"drop":"value"}}`
	post := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
	post.Header.Set("Content-Type", "application/json")
	w := testFileRequest(t, s, post, "client", 200)
	response := ojson.ParseBytes(w.Body.Bytes())
	if response.Get("output.0.content.0.text").String() != "Door opened" || response.Get("usage.total_tokens").Int() != 7 {
		t.Fatalf("wrong video response: %s", w.Body.String())
	}
}
