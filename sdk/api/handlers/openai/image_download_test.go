package openai

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

// Terminate CONNECT locally without ever opening a connection to the image host.
func newImageTunnel(t *testing.T, destination string, serve func(net.Conn, *bufio.Reader)) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodConnect || req.Host != destination || req.Header.Get("Authorization") != "" {
			t.Error("expected CONNECT to a pinned public IP without upstream authorization")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer func() {
			if errClose := conn.Close(); errClose != nil {
				t.Error(errClose)
			}
		}()
		if _, errWrite := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); errWrite != nil {
			t.Error(errWrite)
			return
		}
		serve(conn, rw.Reader)
	}))
	t.Cleanup(server.Close)
	return server
}

func newImageDownloadProxy(t *testing.T, target http.Handler) *httptest.Server {
	t.Helper()
	return newImageTunnel(t, "1.1.1.1:80", func(conn net.Conn, reader *bufio.Reader) {
		get, errRead := http.ReadRequest(reader)
		if errRead != nil {
			t.Error(errRead)
			return
		}
		if get.Method != http.MethodGet || get.Header.Get("Authorization") != "" || get.Header.Get("Cookie") != "" || get.Header.Get("Proxy-Authorization") != "" || get.Referer() != "" {
			t.Error("image GET leaked request headers")
		}
		out := httptest.NewRecorder()
		target.ServeHTTP(out, get)
		if errWrite := out.Result().Write(conn); errWrite != nil {
			t.Error(errWrite)
		}
	})
}

func TestCodexImageDownloadTLSName(t *testing.T) {
	observed := make(chan string, 1)
	proxy := newImageTunnel(t, "1.1.1.1:443", func(conn net.Conn, _ *bufio.Reader) {
		server := tls.Server(conn, &tls.Config{
			GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
				observed <- hello.ServerName
				return nil, errors.New("stop after ClientHello")
			},
		})
		_ = server.Handshake()
	})
	client := newCodexImageClient(proxy.URL)
	client.Transport.(*imageDownloadTransport).lookupIP = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
	}
	_, _, err := codexImageBase64(t.Context(), client, "https://img.example.test/image?signature=private", maxCodexImageBytes)
	if err == nil || strings.Contains(err.Error(), "signature") {
		t.Fatal("expected a sanitized TLS error")
	}
	select {
	case name := <-observed:
		if name != "img.example.test" {
			t.Errorf("TLS server name = %q, expected original image host", name)
		}
	default:
		t.Fatal("proxy did not receive a TLS ClientHello")
	}
}

type imageReplyExecutor struct {
	xaiImagesCaptureExecutor
	payload string
}

func (e *imageReplyExecutor) Execute(_ context.Context, _ *auth.Auth, _ executor.Request, _ executor.Options) (executor.Response, error) {
	return executor.Response{Payload: []byte(e.payload)}, nil
}

func TestCodexImageDownloadProxyPolicy(t *testing.T) {
	png, err := base64.StdEncoding.DecodeString(testImagePNG)
	if err != nil {
		t.Fatal(err)
	}
	proxy := newImageDownloadProxy(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Query().Get("signature") != "private" {
			t.Error("image GET lost its signed query")
		}
		_, _ = w.Write(png)
	}))
	for _, tc := range []struct{ name, credential, global string }{
		{"credential", proxy.URL, "http://127.0.0.1:1"},
		{"global", "", proxy.URL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newXAIImagesRoutingTestHandler(t, false, t.Name(), "", []string{defaultXAIImagesModel})
			h.UpdateClients(&config.SDKConfig{ProxyURL: tc.global})
			cred, _ := h.AuthManager.GetByID(t.Name())
			cred.ProxyURL = tc.credential
			if _, errUpdate := h.AuthManager.Update(t.Context(), cred); errUpdate != nil {
				t.Fatal(errUpdate)
			}
			exec := &imageReplyExecutor{payload: `{"data":[{}, {"b64_json":"AA==","url":"https://127.0.0.1/signed?signature=private"}, {"url":" "}, {"url":"http://1.1.1.1/image?signature=private","generation_id":"last"},{}]}`}
			h.AuthManager.RegisterExecutor(exec)
			router := gin.New()
			router.POST(imagesGenerationsPath, h.ImagesGenerations)
			generate := func() *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodPost, imagesGenerationsPath, strings.NewReader(`{"model":"grok-imagine-image","prompt":"draw"}`))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("User-Agent", "Codex Desktop/0.177.4")
				req.Header.Set("Authorization", "Bearer client-key")
				req.Header.Set("Cookie", "client-cookie")
				out := httptest.NewRecorder()
				router.ServeHTTP(out, req)
				return out
			}
			out := generate()
			data := ojson.GetBytes(out.Body.Bytes(), "data")
			if out.Code != http.StatusOK || len(data.Array()) != 2 || strings.Contains(out.Body.String(), "signature") ||
				data.Get("0.b64_json").String() != "AA==" || data.Get("1.b64_json").String() != testImagePNG || data.Get("1.generation_id").String() != "last" {
				t.Fatalf("expected two valid images without signed URLs, status = %d", out.Code)
			}
			exec.payload = `{"data":[{}, {"url":" ","b64_json":""}]}`
			if out = generate(); out.Code != http.StatusBadGateway || !strings.Contains(out.Body.String(), "upstream did not return image output") {
				t.Fatalf("expected an empty image error, got %d: %s", out.Code, out.Body.String())
			}
		})
	}
}

func TestCodexImageDownloadEnvironment(t *testing.T) {
	// net/http caches the process environment on first use. Test with a fresh
	// cache and synthetic proxy settings, without dialing any destination.
	if os.Getenv("CLIPROXY_TEST_IMAGE_PROXY") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCodexImageDownloadEnvironment$")
		cmd.Env = append(os.Environ(), "CLIPROXY_TEST_IMAGE_PROXY=1", "REQUEST_METHOD=",
			"HTTP_PROXY=http://127.0.0.1:1", "http_proxy=http://127.0.0.1:1",
			"HTTPS_PROXY=http://127.0.0.1:1", "https_proxy=http://127.0.0.1:1",
			"NO_PROXY=bypass.example.test", "no_proxy=bypass.example.test")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("image proxy test: %v\n%s", err, out)
		}
		return
	}
	for _, tc := range []struct {
		policy, target string
		useProxy       bool
	}{
		{"direct", "https://img.example.test", false},
		{"none", "http://img.example.test", false},
		{"", "https://bypass.example.test", false},
		{"", "https://img.example.test", true},
		{"", "http://img.example.test", true},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.target, nil)
		dialer, err := newCodexImageClient(tc.policy).Transport.(*imageDownloadTransport).proxyDialer(req)
		if err != nil || (dialer != nil) != tc.useProxy {
			t.Errorf("policy=%q target=%q: expected proxy=%v", tc.policy, tc.target, tc.useProxy)
		}
	}
}
