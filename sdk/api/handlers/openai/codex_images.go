package openai

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/httpfetch"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
)

// Limit the combined binary size of images materialized from URLs in one response.
const maxCodexImageBytes = 64 << 20

// Image URLs come from the upstream. Use a direct, credential-free transport and
// check the actual destination of every connection, including redirects.
var codexImageClient = &http.Client{
	Transport: &http.Transport{
		DialContext:       (&net.Dialer{Control: checkImageDestination}).DialContext,
		DisableKeepAlives: true,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !validImageURL(req.URL) {
			return errors.New("invalid image redirect")
		}
		req.Header.Del("Referer")
		return nil
	},
}

func checkImageDestination(_, address string, _ syscall.RawConn) error {
	target, err := netip.ParseAddrPort(address)
	if err != nil || !util.IsPublicProxyTarget(target.Addr().Unmap()) {
		return errors.New("image address is not public")
	}
	return nil
}

func validImageURL(u *url.URL) bool {
	if u.Hostname() == "" || u.User != nil {
		return false
	}
	port := u.Port()
	return (u.Scheme == "https" && (port == "" || port == "443")) ||
		(u.Scheme == "http" && (port == "" || port == "80"))
}

func codexImageBase64(ctx context.Context, client httpfetch.Doer, rawURL string, remaining int64) (string, int64, error) {
	if remaining <= 0 {
		return "", 0, errors.New("image response exceeds size limit")
	}
	if strings.HasPrefix(rawURL, "data:image/") {
		meta, encoded, ok := strings.Cut(rawURL, ",")
		if !ok || !strings.HasSuffix(meta, ";base64") {
			return "", 0, errors.New("invalid image data URL")
		}
		size, errValidate := base64.StdEncoding.ValidateString(encoded)
		if errValidate != nil || size == 0 || int64(size) > remaining {
			return "", 0, errors.New("invalid or oversized base64 image")
		}
		return encoded, int64(size), nil
	}

	u, errParse := url.Parse(rawURL)
	if errParse != nil || !validImageURL(u) {
		return "", 0, errors.New("missing or invalid image URL")
	}
	data, errFetch := httpfetch.GetBytes(ctx, client, rawURL, nil, remaining)
	if errFetch != nil {
		// Network errors can contain signed URLs or an upstream error body.
		return "", 0, errors.New("could not download image from upstream")
	}
	if !strings.HasPrefix(http.DetectContentType(data), "image/") {
		return "", 0, errors.New("upstream URL did not return an image")
	}
	return base64.StdEncoding.EncodeToString(data), int64(len(data)), nil
}

// Codex requires b64_json on every item even though it omits response_format.
func codexImageResponse(ctx context.Context, payload []byte, client httpfetch.Doer) ([]byte, error) {
	data := ojson.GetBytesNoCopy(payload, "data")
	items := data.Array()
	if !data.IsArray() || len(items) == 0 {
		return nil, errors.New("upstream did not return image output")
	}
	doc := ojson.NewDoc(payload)
	remaining := int64(maxCodexImageBytes)
	for i, item := range items {
		if b64 := item.Get("b64_json"); b64.Type == ojson.String && strings.TrimSpace(b64.String()) != "" {
			continue
		}
		encoded, size, err := codexImageBase64(ctx, client, strings.TrimSpace(item.Get("url").String()), remaining)
		if err != nil {
			return nil, fmt.Errorf("upstream image data[%d]: %w", i, err)
		}
		remaining -= size
		path := "data." + strconv.Itoa(i)
		_ = doc.Delete(path + ".url")
		_ = doc.Set(path+".b64_json", encoded)
	}
	if created := ojson.GetBytesNoCopy(payload, "created"); created.Type != ojson.Number || created.Int() < 0 {
		_ = doc.Set("created", time.Now().Unix())
	}
	return doc.Bytes(), nil
}
