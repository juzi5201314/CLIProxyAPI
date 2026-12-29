package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

const videoViewPath = "/v1/files/file_once/video/view"

func videoViewRequest(body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, videoViewPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func videoViewServer(t *testing.T, key string, upstream *auth.Auth, rt filesTransport) *Server {
	t.Helper()
	cfg := &config.Config{SDKConfig: config.SDKConfig{APIKeys: []string{key, "other-client"}}}
	s := newTestServerWithConfig(t, cfg)
	m := s.handlers.AuthManager
	m.RegisterExecutor(executor.NewCodexAutoExecutor(cfg))
	if _, err := m.Register(t.Context(), upstream); err != nil {
		t.Fatal(err)
	}
	registry.GetGlobalRegistry().RegisterClient(upstream.ID, "codex", []*registry.ModelInfo{{ID: "gpt-6.3-astra"}})
	t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(upstream.ID) })
	m.SetRoundTripperProvider(rt)
	return s
}

func videoKeyAuth() *auth.Auth {
	return &auth.Auth{ID: "view-key", Provider: "codex", Status: auth.StatusActive, Attributes: map[string]string{
		"api_key": "edge-key", "base_url": "https://edge.invalid/custom/v1/", auth.AttributeForceFilePurposeUserData: "true",
	}}
}

func TestFilesVideoViewOAuthAndChainedCPA(t *testing.T) {
	for _, chained := range []bool{false, true} {
		name := "direct"
		if chained {
			name = "chained"
		}
		t.Run(name, func(t *testing.T) {
			const image = `{"type":"image","mimeType":"image/jpeg","data":"ZnJhbWU=","timestamp_seconds":5.12,"_meta":{"codex/imageDetail":"high","token":"private"}}`
			const audio = `{"type":"audio","mimeType":"audio/wav","data":"YXVkaW8=","start_seconds":5.01}`
			cases := []struct{ request, result, path, value string }{
				{`{"modalities":[]}`, `{"content":[{"type":"text","text":"{\"duration_seconds\":12.5,\"has_audio\":true}"}]}`, "metadata.duration_seconds", "12.5"},
				{`{"start":5,"end":8,"fps":10,"resolution":720,"modalities":["frames"]}`, `{"content":[` + image + `]}`, "content.0.timestamp_seconds", "5.12"},
				{`{"start":5,"end":6,"modalities":["audio"]}`, `{"content":[` + audio + `]}`, "content.0.data", "YXVkaW8="},
				{`{"start":5,"end":8,"fps":12.5,"resolution":{"width":1280,"height":720},"modalities":["frames","audio"]}`, `{"content":[{"type":"text","text":"actual sample"},` + audio + `,` + image + `],"structuredContent":{"sampling":{"fps":10},"next_cursor":"opaque+/=","download_url":"https://host.invalid?sig=private","access_token":"private"},"_meta":{"private":"private"}}`, "next_cursor", "opaque+/="},
				{`{"cursor":"opaque+/="}`, `{"content":[{"type":"text","text":"{\"next_cursor\":null}"},` + image + `]}`, "content.1.data", "ZnJhbWU="},
				{`{"start":10,"end":11,"fps":60,"resolution":2048}`, `{"content":[` + image + `]}`, "content.0._meta.codex/imageDetail", "high"},
			}
			var uploads, views, closes int
			owner := &auth.Auth{ID: "view-oauth", Provider: "codex", Status: auth.StatusActive, Metadata: map[string]any{"access_token": "private-oauth", "account_id": "test-acct"}}
			edge := videoViewServer(t, "edge-key", owner, func(r *http.Request) (*http.Response, error) {
				if r.Method == "PUT" && r.URL.Host == "blob.blob.core.windows.net" {
					data, err := io.ReadAll(r.Body)
					if err != nil || string(data) != "full video" || r.Header.Get("Authorization") != "" {
						t.Fatal("wrong signed PUT")
					}
					uploads++
					return fileReply(201, ""), nil
				}
				if r.URL.Host != "chatgpt.com" || r.Header.Get("Authorization") != "Bearer private-oauth" || r.Header.Get("ChatGPT-Account-ID") != "test-acct" {
					t.Fatalf("wrong account or destination: %s", r.URL.Path)
				}
				if r.Method == "DELETE" && r.URL.Path == "/backend-api/ps/mcp" {
					closes++
					return fileReply(204, ""), nil
				}
				if r.Method == "DELETE" && r.URL.Path == "/backend-api/files/file_once" {
					return fileReply(200, `{"id":"file_once","deleted":true}`), nil
				}
				b, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				root := ojson.ParseBytes(b)
				switch r.URL.Path {
				case "/backend-api/files":
					if root.Get("codex_model").String() != "gpt-6.3-astra" || root.Get("codex_action_name").String() != "video_view" {
						t.Fatalf("missing connector context: %s", b)
					}
					return fileReply(200, `{"file_id":"file_once","upload_url":"https://blob.blob.core.windows.net/in?sig=private"}`), nil
				case "/backend-api/files/file_once/uploaded":
					return fileReply(200, `{"status":"success","download_url":"https://blob.blob.core.windows.net/out?sig=private"}`), nil
				case "/backend-api/ps/mcp":
					switch root.Get("method").String() {
					case "initialize":
						res := fileReply(200, `{"id":0,"result":{"protocolVersion":"2025-06-18"}}`)
						res.Header.Set("Mcp-Session-Id", "private-session")
						return res, nil
					case "notifications/initialized":
						return fileReply(202, ""), nil
					case "tools/call":
						args := root.Get("params.arguments")
						if views >= len(cases) || root.Get("params.name").String() != "video_understanding.video_view" || args.Get("source_ref").String() != "sediment://file_once" {
							t.Fatalf("unexpected MCP call: %s", b)
						}
						tc := cases[views]
						for _, field := range []string{"start", "end", "fps", "resolution", "modalities", "cursor"} {
							if args.Get(field).Raw != ojson.Get(tc.request, field).Raw {
								t.Fatalf("%s changed: %s", field, args.Raw)
							}
						}
						views++
						return fileReply(200, `{"id":1,"result":`+tc.result+`}`), nil
					}
				}
				t.Fatalf("unexpected upstream, including inference: %s", r.URL.Path)
				return nil, nil
			})
			s, key, kind := edge, "edge-key", "oauth"
			if chained {
				s = videoViewServer(t, "local-key", videoKeyAuth(), func(r *http.Request) (*http.Response, error) {
					if r.URL.Host != "edge.invalid" || !strings.HasPrefix(r.URL.Path, "/custom/v1/files") || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer edge-key" || r.Header.Get("OpenAI-Project") != "project" || r.Header.Get("OpenAI-Organization") != "org" || r.Header.Get("X-CPA-Files-Auth-Kind") != "" {
						t.Fatalf("lost hop binding: %s", r.URL.Path)
					}
					// Only wire data crosses a CPA hop, never the local FilesScope.
					req := httptest.NewRequestWithContext(t.Context(), r.Method, strings.TrimPrefix(r.URL.Path, "/custom"), r.Body)
					req.ContentLength, req.Header = r.ContentLength, r.Header.Clone()
					w := httptest.NewRecorder()
					edge.engine.ServeHTTP(w, req)
					return w.Result(), nil
				})
				key, kind = "local-key", "api_key"
			}
			upload := testFileUpload(t, "clip.mp4", []byte("full video"), map[string]string{"purpose": "user_data"})
			upload.Header.Set("X-CPA-Files-Model", "gpt-6.3-astra")
			upload.Header.Set("X-CPA-Files-Auth-Kind", kind)
			upload.Header.Set("OpenAI-Project", "project")
			upload.Header.Set("OpenAI-Organization", "org")
			testFileRequest(t, s, upload, key, 200)
			if _, err := edge.handlers.AuthManager.Register(t.Context(), &auth.Auth{ID: "view-other", Provider: "codex", Status: auth.StatusActive, Attributes: map[string]string{"priority": "100"}, Metadata: map[string]any{"access_token": "other", "account_id": "other"}}); err != nil {
				t.Fatal(err)
			}
			for _, tc := range cases {
				w := testFileRequest(t, s, videoViewRequest(tc.request), key, 200)
				got := ojson.Parse(w.Body.String())
				if got.Get("file_id").String() != "file_once" || got.Get(tc.path).String() != tc.value || strings.Contains(got.Raw, "private") || w.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("unexpected view: %s", got.Raw)
				}
				if tc.path == "next_cursor" && (got.Get("content.0.text").String() != "actual sample" || got.Get("content.1.data").String() != "YXVkaW8=" || got.Get("content.2.data").String() != "ZnJhbWU=" || got.Get("structuredContent.sampling.fps").Int() != 10) {
					t.Fatalf("lost media or sampling: %s", got.Raw)
				}
			}
			if uploads != 1 || views != len(cases) || closes != views {
				t.Fatalf("uploads=%d views=%d closes=%d", uploads, views, closes)
			}
			// Reusing an auth ID for a different ChatGPT account must not
			// grant that account access, even through the API-key proxy.
			changed := owner.Clone()
			changed.Metadata["account_id"] = "another-account"
			if _, err := edge.handlers.AuthManager.Update(t.Context(), changed); err != nil {
				t.Fatal(err)
			}
			testFileRequest(t, s, videoViewRequest(`{}`), key, 409)
			if _, err := edge.handlers.AuthManager.Update(t.Context(), owner); err != nil {
				t.Fatal(err)
			}
			testFileRequest(t, s, httptest.NewRequest("DELETE", "/v1/files/file_once", nil), key, 200)
			testFileRequest(t, s, videoViewRequest(`{}`), key, 404)
		})
	}
}

func TestFilesVideoViewPublicAPIIsNotAConnector(t *testing.T) {
	upstream := videoKeyAuth()
	delete(upstream.Attributes, "base_url")
	delete(upstream.Attributes, auth.AttributeForceFilePurposeUserData)
	s := videoViewServer(t, "client", upstream, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.openai.com" || r.URL.Path != "/v1/files" {
			t.Fatal("sent a video view to the public API")
		}
		return fileReply(200, `{"id":"file_once","object":"file"}`), nil
	})
	testFileRequest(t, s, testFileUpload(t, "clip.mp4", []byte("video"), map[string]string{"purpose": "user_data"}), "client", 200)
	w := testFileRequest(t, s, videoViewRequest(`{}`), "client", 501)
	if ojson.Get(w.Body.String(), "error.code").String() != "upstream_video_view_unsupported" {
		t.Fatal(w.Body.String())
	}
}

func TestFilesVideoViewBindingAndErrors(t *testing.T) {
	var calls int
	var next *http.Response
	upstream := videoKeyAuth()
	s := videoViewServer(t, "client", upstream, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "edge.invalid" || r.Header.Get("Authorization") != "Bearer edge-key" {
			t.Fatal("changed destination")
		}
		switch r.URL.Path {
		case "/custom/v1/files":
			return fileReply(200, `{"object":"file","id":"file_once"}`), nil
		case "/custom/v1/files/file_once":
			return fileReply(200, `{"object":"file","id":"file_once"}`), nil
		case "/custom/v1/files/file_once/video/view":
			if next != nil {
				return next, nil
			}
		}
		t.Fatalf("unexpected request to %s", r.URL.Path)
		return nil, nil
	})
	view := func(key string, code int) *httptest.ResponseRecorder {
		return testFileRequest(t, s, videoViewRequest(`{"modalities":["audio"]}`), key, code)
	}
	view("bad", 401)
	view("client", 404)
	testFileRequest(t, s, httptest.NewRequest("GET", "/v1/files/file_once", nil), "client", 200)
	view("client", 404)
	testFileRequest(t, s, testFileUpload(t, "clip.mp4", []byte("video"), nil), "client", 200)
	testFileRequest(t, s, httptest.NewRequest("GET", "/v1/files/file_once", nil), "other-client", 200)
	view("other-client", 404)
	bad := videoViewRequest(`{}`)
	bad.Header.Set("OpenAI-Project", "different")
	testFileRequest(t, s, bad, "client", 409)
	bad = videoViewRequest(`{}`)
	bad.Header.Set("X-CPA-Files-Auth-Kind", "oauth")
	testFileRequest(t, s, bad, "client", 409)
	testFileRequest(t, s, videoViewRequest(`{"cursor":"a","source_ref":"file_other"}`), "client", 400)
	testFileRequest(t, s, videoViewRequest(strings.Repeat(" ", 65537)), "client", 413)
	if calls != 3 {
		t.Fatalf("unbound/invalid references went upstream: %d", calls)
	}
	for _, tc := range []struct {
		code int
		body string
		want int
	}{
		{404, `404 page not found`, 501}, {404, `{"error":{"code":"file_not_found"}}`, 404},
		{404, `Cannot POST /v1/files/file_once/video/view`, 501}, {404, `{"detail":"File not found"}`, 404},
		{400, `{"error":{"code":"upstream_video_view_unsupported"}}`, 501},
		{405, "", 501}, {501, `{"error":{"message":"private"}}`, 501}, {400, `{"error":{"code":"unsupported_endpoint"}}`, 501},
		{403, "private", 403}, {429, "private", 429}, {302, "", 502},
		{403, `{"error":{"code":"unsupported_endpoint"}}`, 403},
		{200, `{"file_id":"file_other","content":[]}`, 502}, {200, `{"object":"response","output_text":"private"}`, 501},
		{200, `{"file_id":"file_once","content":[{"type":"audio","data":"YQ==","mimeType":"audio/wav","download_url":"https://cdn.invalid?sig=private"}],"_meta":{"auth":"private"}}`, 200},
	} {
		next = fileReply(tc.code, tc.body)
		next.Header.Set("Location", "https://cdn.invalid?sig=private")
		next.Header.Set("Set-Cookie", "private")
		before := calls
		w := view("client", tc.want)
		if calls != before+1 || strings.Contains(w.Body.String(), "private") || w.Header().Get("Location") != "" || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("retried or leaked a secret: %s", w.Body)
		}
		if tc.want == 501 && ojson.Get(w.Body.String(), "error.code").String() != "upstream_video_view_unsupported" {
			t.Fatalf("unexpected error: %s", w.Body)
		}
	}
	next = fileReply(200, "")
	next.ContentLength = (64 << 20) + 1
	view("client", 502)
	before := calls
	override := upstream.Clone()
	override.Attributes["header:OpenAI-Project"] = "different"
	if _, err := s.handlers.AuthManager.Update(t.Context(), override); err != nil {
		t.Fatal(err)
	}
	view("client", 409)
	changed := upstream.Clone()
	changed.Attributes["base_url"] = "https://other.invalid/v1"
	if _, err := s.handlers.AuthManager.Update(t.Context(), changed); err != nil {
		t.Fatal(err)
	}
	view("client", 409)
	if calls != before {
		t.Fatal("sent a reference after provider change")
	}
}

func TestFilesVideoViewExpiredAndCancellation(t *testing.T) {
	var expired bool
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := videoViewServer(t, "client", videoKeyAuth(), func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/custom/v1/files" {
			if expired {
				return fileReply(200, `{"object":"file","id":"file_once","expires_at":1}`), nil
			}
			return fileReply(200, `{"object":"file","id":"file_once"}`), nil
		}
		if expired {
			t.Fatal("expired reference reached upstream")
		}
		cancel()
		if r.Context().Err() != context.Canceled {
			t.Fatal("upstream context not canceled")
		}
		return nil, r.Context().Err()
	})
	upload := func() { testFileRequest(t, s, testFileUpload(t, "clip.mp4", []byte("video"), nil), "client", 200) }
	upload()
	r := videoViewRequest(`{}`).WithContext(ctx)
	r.Header.Set("Authorization", "Bearer client")
	s.engine.ServeHTTP(httptest.NewRecorder(), r)
	if ctx.Err() == nil {
		t.Fatal("view did not reach upstream")
	}
	expired = true
	upload()
	testFileRequest(t, s, videoViewRequest(`{}`), "client", 404)
}
