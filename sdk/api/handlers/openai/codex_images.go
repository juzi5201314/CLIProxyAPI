package openai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/httpfetch"
)

// Limit the combined binary size of images materialized from URLs in one response.
const maxCodexImageBytes = 64 << 20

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
func codexImageResponse(ctx context.Context, payload []byte, client httpfetch.Doer, routed bool) ([]byte, error) {
	data := ojson.GetBytesNoCopy(payload, "data")
	items := data.Array()
	if !data.IsArray() || len(items) == 0 {
		return nil, errors.New("upstream did not return image output")
	}
	doc := ojson.NewDoc(payload)
	remaining := int64(maxCodexImageBytes)
	kept := 0
	for i, item := range items {
		b64 := item.Get("b64_json")
		hasBase64 := b64.Type == ojson.String && strings.TrimSpace(b64.String()) != ""
		imageURL := item.Get("url")
		path := "data." + strconv.Itoa(kept)
		if !hasBase64 {
			rawURL := strings.TrimSpace(imageURL.String())
			// The xAI/compat response adapter skips empty entries in a partial batch.
			if !routed && rawURL == "" {
				_ = doc.Delete(path)
				continue
			}
			encoded, size, err := codexImageBase64(ctx, client, rawURL, remaining)
			if err != nil {
				return nil, fmt.Errorf("upstream image data[%d]: %w", i, err)
			}
			remaining -= size
			_ = doc.Set(path+".b64_json", encoded)
		}
		if imageURL.Exists() {
			_ = doc.Delete(path + ".url")
		}
		kept++
	}
	if kept == 0 {
		return nil, errors.New("upstream did not return image output")
	}
	if created := ojson.GetBytesNoCopy(payload, "created"); created.Type != ojson.Number || created.Int() < 0 {
		_ = doc.Set("created", time.Now().Unix())
	}
	return doc.Bytes(), nil
}
