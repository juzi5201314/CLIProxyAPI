package codexvideo

import (
	"context"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
)

// ReadPage accepts only a page for the requested file. A proxy must not pass
// through arbitrary JSON, HTML, upstream credentials or a model completion.
func (v ViewRequest) ReadPage(ctx context.Context, id string, body io.Reader, token string) (*ojson.Doc, error) {
	raw, err := io.ReadAll(&limitedReader{r: body, remaining: MaxViewResponseBytes})
	if err != nil {
		return nil, err
	}
	if !ojson.ValidBytes(raw) || !utf8.Valid(raw) {
		return nil, errInvalidView
	}
	file := ojson.GetBytesNoCopy(raw, "file_id")
	if !file.Exists() {
		return nil, ErrViewUnsupported
	}
	if file.Str != id {
		return nil, errInvalidView
	}
	return v.page(ctx, id, raw, token)
}

// MCP tool errors are not HTTP errors. Only classify recognizable failures;
// never forward the connector's free-form diagnostic or auth challenge.
func viewToolError(text string) error {
	msg := strings.ToLower(truncate(text))
	switch {
	case strings.Contains(msg, "permission denied"), strings.Contains(msg, "forbidden"):
		return upstreamStatus{code: 403}
	case strings.Contains(msg, "file not found"), strings.Contains(msg, "source not found"):
		return upstreamStatus{code: 404}
	case missingViewTool(msg):
		return ErrViewUnsupported
	default:
		return errInvalidView
	}
}

// page projects a CallToolResult (or another CPA's page). Keep media in its
// original position, including interleaved descriptions and timing blocks.
// Never infer coverage from the request or split a page into model turns.
func (v ViewRequest) page(ctx context.Context, id string, raw []byte, secrets ...string) (*ojson.Doc, error) {
	content := ojson.GetBytesNoCopy(raw, "content")
	if ojson.GetBytesNoCopy(raw, "_meta.mcp/www_authenticate").Exists() {
		return nil, upstreamStatus{code: 401}
	}
	if ojson.GetBytesNoCopy(raw, "isError").Bool() {
		return nil, viewToolError(content.Get("0.text").Str)
	}
	if !content.IsArray() {
		return nil, errInvalidView
	}
	out := ojson.NewDocString(`{"content":[]}`)
	if err := out.Set("file_id", id); err != nil {
		return nil, err
	}
	info := viewInfo{secrets: secrets}
	for _, field := range []string{"metadata", "structuredContent", "sampling", "pagination"} {
		value := ojson.GetBytesNoCopy(raw, field)
		if !value.IsObject() {
			continue
		}
		if err := info.add(out, field, value); err != nil {
			return nil, err
		}
		if field == "metadata" || field == "structuredContent" {
			info.observe(value)
		} else if field == "pagination" {
			info.observeCursor(value)
		}
	}
	meta := ojson.GetBytesNoCopy(raw, "_meta")
	if err := info.mcpHints(out, "_meta", meta); err != nil {
		return nil, err
	}
	if value := meta.Get("metadata"); value.IsObject() {
		info.observe(value)
	}
	hasMedia := false
	i := 0
	for block := range content.Values() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		path := "content." + strconv.Itoa(i)
		// Bound bookkeeping independently of base64 size, even for an
		// upstream sending millions of tiny blocks instead of media.
		data := block.Get("data")
		info.descriptiveBytes += len(block.Raw) - len(data.Raw)
		if info.descriptiveBytes > maxJSONResponseBytes {
			return nil, ErrViewTooLarge
		}
		kind := block.Get("type").Str
		if err := out.Set(path+".type", kind); err != nil {
			return nil, err
		}
		switch kind {
		case "text":
			text := block.Get("text")
			if text.Type != ojson.String || block.Get("_meta.codex/encryptedContent").Bool() {
				return nil, errInvalidView
			}
			if err := info.text(out, path+".text", text.Str); err != nil {
				return nil, err
			}
		case "image", "audio":
			if (kind == "image" && !v.frames) || (kind == "audio" && !v.audio) {
				return nil, errInvalidView
			}
			if err := addMedia(out, path, kind, block, data); err != nil {
				return nil, err
			}
			hasMedia = true
		default:
			// No dereferencing resource links or dropping unsupported media.
			return nil, errInvalidView
		}
		if err := info.blockHints(out, path, block); err != nil {
			return nil, err
		}
		i++
	}
	if (v.frames || v.audio) && !hasMedia {
		return nil, errInvalidView
	}
	if i == 0 && !info.metadata.Exists() {
		return nil, errInvalidView
	}
	if info.metadata.Exists() && !out.Get("metadata").Exists() {
		if err := info.add(out, "metadata", info.metadata); err != nil {
			return nil, err
		}
	}
	cursor := ojson.GetBytesNoCopy(raw, "next_cursor")
	if !cursor.Exists() {
		cursor = ojson.GetBytesNoCopy(raw, "nextCursor")
	}
	if !cursor.Exists() {
		cursor = info.cursor
	}
	if cursor.Exists() {
		if cursor.Type != ojson.Null && (!validCursor(cursor) || info.privateText(cursor.Str)) {
			return nil, errInvalidView
		}
		if err := out.SetRaw("next_cursor", cursor.Raw); err != nil {
			return nil, err
		}
	}
	if out.Len() > MaxViewResponseBytes {
		return nil, ErrViewTooLarge
	}
	return out, nil
}

// Codex accepts either MIME spelling, bare base64 and complete data URLs.
// Normalize to one representation without decoding or transcoding the media.
func addMedia(out *ojson.Doc, path, kind string, block, data ojson.Result) error {
	encoded := data.Str
	mime := block.Get("mimeType").Str
	if mime == "" {
		mime = block.Get("mime_type").Str
	}
	if len(encoded) >= 5 && strings.EqualFold(encoded[:5], "data:") {
		header, body, ok := strings.Cut(encoded[5:], ",")
		if !ok || !strings.HasSuffix(header, ";base64") {
			return errInvalidView
		}
		media := strings.TrimSuffix(header, ";base64")
		if mime != "" && !strings.EqualFold(mime, media) {
			return errInvalidView
		}
		mime, encoded = media, body
	}
	if mime != "" {
		if !validMediaMIME(mime, kind) {
			return errInvalidView
		}
		if err := out.Set(path+".mimeType", mime); err != nil {
			return err
		}
	}
	if n, err := base64.StdEncoding.ValidateString(encoded); err != nil || n == 0 {
		return errInvalidView
	}
	if len(encoded) == len(data.Str) {
		return out.SetRaw(path+".data", data.Raw)
	}
	return out.Set(path+".data", encoded)
}

// The Apps tool can send metadata in structuredContent or as JSON text.
// Retain the text block even when it is a compatibility copy.
type viewInfo struct {
	secrets          []string
	descriptiveBytes int
	metadata, cursor ojson.Result
}

func (p *viewInfo) observe(value ojson.Result) {
	if !p.metadata.Exists() {
		p.metadata = value.Get("metadata")
		if !p.metadata.IsObject() {
			p.metadata = value
		}
	}
	p.observeCursor(value)
}

func (p *viewInfo) observeCursor(value ojson.Result) {
	for _, path := range []string{"next_cursor", "nextCursor", "pagination.next_cursor", "metadata.next_cursor"} {
		if p.cursor.Exists() {
			return
		}
		p.cursor = value.Get(path)
	}
}

func (p *viewInfo) blockHints(out *ojson.Doc, path string, block ojson.Result) error {
	for key, value := range block.All() {
		switch key.Str {
		case "type", "text", "data", "mimeType", "mime_type":
			continue
		case "_meta":
			if err := p.mcpHints(out, path+"._meta", value); err != nil {
				return err
			}
		default:
			if !privateViewKey(key.Str) && !p.privateText(key.Str) {
				if err := p.add(out, path+"."+ojson.Escape(key.Str), value); err != nil {
					return err
				}
			}
		}
	}
	p.observeCursor(block)
	return nil
}

// MCP _meta is private by default. Only expose specific media hints.
func (p *viewInfo) mcpHints(out *ojson.Doc, path string, meta ojson.Result) error {
	if !meta.IsObject() {
		return nil
	}
	p.observeCursor(meta)
	for key, hint := range meta.All() {
		switch key.Str {
		case "codex/imageDetail", "timestamp", "timestamp_seconds", "timestamps", "start", "start_seconds", "end", "end_seconds", "duration_seconds", "fps", "sampling", "resolution", "sample_rate", "sample_rate_hz", "metadata", "next_cursor":
			if err := p.add(out, path+"."+key.Str, hint); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *viewInfo) text(out *ojson.Doc, path, text string) error {
	if value := ojson.Parse(text); (value.IsObject() || value.IsArray()) && ojson.Valid(text) {
		if value.IsObject() {
			p.observe(value)
		}
		clean, err := p.clean(value)
		if err != nil {
			return err
		}
		text = clean
	} else if p.privateText(text) {
		text = "[redacted]"
	}
	return out.Set(path, text)
}

func (p *viewInfo) add(out *ojson.Doc, path string, value ojson.Result) error {
	clean, err := p.clean(value)
	if err != nil {
		return err
	}
	return out.SetRaw(path, clean)
}

func privateViewKey(key string) bool {
	key = strings.ToLower(key)
	if key == "_meta" || key == "source_ref" || key == "_codex_apps" {
		return true
	}
	for _, part := range []string{"auth", "token", "cookie", "credential", "secret", "password", "api_key", "apikey", "api-key", "signature", "url", "uri", "header", "account", "session"} {
		if strings.Contains(key, part) {
			return true
		}
	}
	return false
}

func (p *viewInfo) privateText(text string) bool {
	for _, secret := range p.secrets {
		if secret != "" && (text == secret || len(secret) >= 6 && strings.Contains(text, secret)) {
			return true
		}
	}
	s := strings.ToLower(text)
	for _, marker := range []string{"https:", "http:", "sig=", "bearer ", "authorization:", "access_token", "refresh_token", "chatgpt-account-id", "api_key", "mcp-session-id", "x-amz-signature", "x-goog-signature"} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

// Sanitize decoded keys and strings, not raw JSON substrings. Inspect only
// bounded descriptive fields; media data never goes through this path.
func (p *viewInfo) clean(v ojson.Result) (string, error) {
	if len(v.Raw) > maxJSONResponseBytes {
		return "", ErrViewTooLarge
	}
	if !v.IsObject() && !v.IsArray() {
		if p.privateText(v.Str) {
			return `"[redacted]"`, nil
		}
		return v.Raw, nil
	}
	doc := ojson.NewDocString(v.Raw)
	if err := p.scrub(doc, v, "", 0); err != nil {
		return "", err
	}
	return doc.String(), nil
}

func (p *viewInfo) scrub(doc *ojson.Doc, v ojson.Result, prefix string, depth int) error {
	if depth > 32 {
		return errInvalidView
	}
	index := 0
	var seen map[string]bool
	if v.IsObject() {
		seen = make(map[string]bool)
	}
	for key, value := range v.All() {
		var path string
		if seen != nil {
			if seen[key.Str] {
				return errInvalidView
			}
			seen[key.Str] = true
			path = prefix + ojson.Escape(key.Str)
			if privateViewKey(key.Str) || p.privateText(key.Str) {
				if err := doc.Delete(path); err != nil {
					return err
				}
				continue
			}
		} else {
			path = prefix + strconv.Itoa(index)
			index++
		}
		if value.IsObject() || value.IsArray() {
			if err := p.scrub(doc, value, path+".", depth+1); err != nil {
				return err
			}
		} else if value.Type == ojson.String && p.privateText(value.Str) {
			if err := doc.Set(path, "[redacted]"); err != nil {
				return err
			}
		}
	}
	return nil
}
