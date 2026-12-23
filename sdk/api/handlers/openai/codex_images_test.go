package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

const testImagePNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

func TestCodexClientImageResponses(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const upstream = `{"created":123,"data":[{"url":"data:image/png;base64,` + testImagePNG + `","generation_id":"first"},{"b64_json":"AA==","image_metadata":{"id":42}}],"usage":{"total_tokens":12}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if model := ojson.GetBytesNoCopy(body, "model").String(); model != gptImage26SunburstModel {
			t.Errorf("upstream model = %q, want %q", model, gptImage26SunburstModel)
		}
		w.Header().Set("Content-Type", "application/json")
		if ojson.GetBytesNoCopy(body, "prompt").String() == "broken" {
			_, _ = io.WriteString(w, `{"created":123,"data":[{"url":"https://127.0.0.1/image?signature=private"}]}`)
			return
		}
		_, _ = io.WriteString(w, upstream)
	}))
	t.Cleanup(server.Close)

	cfg := &config.Config{CodexKey: []config.CodexKey{{
		APIKey: "test-key", BaseURL: server.URL,
		Models: []config.CodexModel{{Name: gptImage26SunburstModel, Alias: defaultImagesToolModel}},
	}}}
	cfg.Payload.Override = []config.PayloadRule{{
		Models: []config.PayloadModelRule{{Name: "gpt-image-*", Match: []map[string]any{{"prompt": "override"}}}},
		Params: map[string]any{"response_format": "url"},
	}}
	manager := auth.NewManager(nil, &auth.RoundRobinSelector{}, nil)
	manager.SetConfig(cfg)
	manager.RegisterExecutor(executor.NewCodexExecutor(cfg))
	cred := &auth.Auth{
		ID: t.Name(), Provider: "codex", Status: auth.StatusActive,
		Attributes: map[string]string{"api_key": "test-key", "base_url": server.URL},
	}
	if _, err := manager.Register(t.Context(), cred); err != nil {
		t.Fatal(err)
	}
	reg := registry.GetGlobalRegistry()
	reg.RegisterClient(cred.ID, cred.Provider, []*registry.ModelInfo{{ID: defaultImagesToolModel, Type: "codex"}})
	t.Cleanup(func() { reg.UnregisterClient(cred.ID) })
	manager.RefreshSchedulerEntry(cred.ID)
	h := NewOpenAIAPIHandler(handlers.NewBaseAPIHandlers(&cfg.SDKConfig, manager))
	router := gin.New()
	router.POST(imagesGenerationsPath, h.ImagesGenerations)
	router.POST(imagesEditsPath, h.ImagesEdits)

	for _, tc := range []struct {
		name, path, client, body string
		passthrough              bool
	}{
		{"desktop", imagesGenerationsPath, "Codex Desktop/0.177.4", `{"model":"gpt-image-2","prompt":"draw"}`, false},
		{"cli edit", imagesEditsPath, "codex_cli_rs/0.177.4", `{"model":"gpt-image-2","prompt":"edit","images":[{"image_url":"data:image/png;base64,AA=="}]}`, false},
		{"explicit URL", imagesGenerationsPath, "Codex Desktop/0.177.4", `{"model":"gpt-image-2","prompt":"draw","response_format":"url"}`, true},
		{"payload URL", imagesGenerationsPath, "Codex Desktop/0.177.4", `{"model":"gpt-image-2","prompt":"override"}`, true},
		{"other client", imagesGenerationsPath, "other/1.0", `{"model":"gpt-image-2","prompt":"draw"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", tc.client)
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, req)
			if resp.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", resp.Code, resp.Body.String())
			}
			if tc.passthrough {
				if resp.Body.String() != upstream {
					t.Fatalf("unexpected response rewrite: %s", resp.Body.String())
				}
				return
			}
			for path, want := range map[string]string{
				"created": "123", "data.0.b64_json": testImagePNG, "data.0.generation_id": "first",
				"data.1.b64_json": "AA==", "data.1.image_metadata.id": "42", "usage.total_tokens": "12",
			} {
				if got := ojson.GetBytesNoCopy(resp.Body.Bytes(), path).String(); got != want {
					t.Errorf("%s = %q, want %q", path, got, want)
				}
			}
		})
	}

	t.Run("unavailable image", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, imagesGenerationsPath, strings.NewReader(`{"model":"gpt-image-2","prompt":"broken"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "Codex Desktop/0.177.4")
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		if resp.Code != http.StatusBadGateway || strings.Contains(resp.Body.String(), "signature") {
			t.Fatalf("expected a sanitized gateway error, got %d: %s", resp.Code, resp.Body.String())
		}
	})
}

func TestCodexImageDownload(t *testing.T) {
	png, err := base64.StdEncoding.DecodeString(testImagePNG)
	if err != nil {
		t.Fatal(err)
	}
	server := newImageDownloadProxy(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "img.example.test" && r.Host != "cdn.example.test" {
			t.Error("image GET did not preserve its original host")
		}
		switch r.URL.Path {
		case "/signed":
			http.Redirect(w, r, "http://cdn.example.test/image", http.StatusFound)
		case "/image":
			_, _ = w.Write(png)
		case "/private":
			http.Redirect(w, r, "http://127.0.0.1/image", http.StatusFound)
		case "/invalid":
			_, _ = io.WriteString(w, "not an image")
		default:
			http.Error(w, "private upstream error", http.StatusForbidden)
		}
	}))
	client := newCodexImageClient(server.URL)
	client.Transport.(*imageDownloadTransport).lookupIP = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		switch host {
		case "img.example.test", "cdn.example.test":
			return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("1.1.1.1")}, nil
		default:
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
	}
	out, err := codexImageResponse(t.Context(), []byte(`{"data":[{"url":"http://img.example.test/signed?signature=private"}]}`), client, true)
	if err != nil {
		t.Fatal(err)
	}
	if ojson.GetBytes(out, "data.0.b64_json").String() != testImagePNG || ojson.GetBytes(out, "data.0.url").Exists() || ojson.GetBytes(out, "created").Int() <= 0 {
		t.Fatalf("unexpected image response: %s", out)
	}
	for _, path := range []string{"invalid", "denied?signature=private", "private", "image"} {
		_, _, errGet := codexImageBase64(t.Context(), client, "http://img.example.test/"+path, int64(len(png)-1))
		if errGet == nil || strings.Contains(errGet.Error(), "private") {
			t.Errorf("%s: expected a sanitized error, got %v", path, errGet)
		}
	}
}

func TestCodexImageDestinations(t *testing.T) {
	for _, address := range []string{"127.0.0.1:80", "10.0.0.5:443", "[::ffff:192.168.1.2]:443", "[::1]:80", "169.254.169.254:80"} {
		if checkImageDestination("tcp", address, nil) == nil {
			t.Errorf("accepted non-public destination %s", address)
		}
	}
	if err := checkImageDestination("tcp", "1.1.1.1:443", nil); err != nil {
		t.Errorf("rejected public destination: %v", err)
	}
	for _, raw := range []string{"file:///tmp/image", "http://user@example.test/image", "https://example.test:8443/image"} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if validImageURL(u) || checkImageRedirect(&http.Request{URL: u}, nil) == nil {
			t.Errorf("accepted disallowed URL %s", raw)
		}
	}
}
