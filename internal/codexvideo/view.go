package codexvideo

import (
	"bytes"
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/MoeForge/moego/ojson"
)

var (
	ErrViewUnsupported = errors.New("codexvideo: upstream does not support video_view")
	ErrViewTooLarge    = errors.New("codexvideo: video_view page exceeds size limit")
	errInvalidView     = errors.New("codexvideo: invalid video_view result")
)

// ViewRequest contains only public video_view arguments. In particular, it
// cannot name a file, URL, tool or account. Omission and [] are distinct.
type ViewRequest struct {
	raw           []byte
	frames, audio bool
}

// ParseViewRequest validates before routing. Preserve omitted fields and the
// original wire values (including an opaque cursor) across CPA hops.
func ParseViewRequest(body []byte) (ViewRequest, error) {
	var req ViewRequest
	root := ojson.ParseBytes(body)
	if !utf8.Valid(body) || !ojson.ValidBytes(body) || !root.IsObject() {
		return req, errors.New("Expected a JSON object")
	}
	var start, end float64
	seen := make(map[string]bool, 6)
	for k, v := range root.All() {
		key := k.String()
		if seen[key] {
			return req, errors.New("Duplicate video_view parameter")
		}
		seen[key] = true
		switch key {
		case "start", "end", "fps":
			n := v.Float()
			if v.Type != ojson.Number || math.IsInf(n, 0) || math.IsNaN(n) {
				return req, errors.New("start, end and fps must be finite numbers")
			}
			switch key {
			case "start":
				start = n
			case "end":
				end = n
			case "fps":
				if n <= 0 || n > 60 {
					return req, errors.New("fps must be in (0, 60]")
				}
			}
		case "resolution":
			if !validResolution(v) {
				return req, errors.New("resolution must be an integer or {width,height}, each in [1, 2048]")
			}
		case "modalities":
			if !v.IsArray() {
				return req, errors.New("modalities must be an array")
			}
			for item := range v.Values() {
				switch {
				case item.Str == "frames" && !req.frames:
					req.frames = true
				case item.Str == "audio" && !req.audio:
					req.audio = true
				default:
					return req, errors.New("modalities may contain frames and audio at most once each")
				}
			}
		case "cursor":
			if !validCursor(v) {
				return req, errors.New("cursor must be a non-empty opaque string, not a URL")
			}
		default:
			return req, errors.New("Unknown video_view parameter")
		}
	}
	if start < 0 || (seen["end"] && end <= start) {
		return req, errors.New("start must be nonnegative and end must be greater than start")
	}
	if !seen["modalities"] {
		// The connector picks the defaults. Do not send synthetic options.
		req.frames, req.audio = true, true
	}
	req.raw = body
	return req, nil
}

func validResolution(v ojson.Result) bool {
	valid := func(dim ojson.Result) bool {
		n, err := strconv.Atoi(dim.Raw)
		return err == nil && n > 0 && n <= 2048
	}
	if !v.IsObject() {
		return valid(v)
	}
	var count int
	for range v.Keys() {
		count++
	}
	return count == 2 && valid(v.Get("width")) && valid(v.Get("height"))
}

func validCursor(v ojson.Result) bool {
	return v.Type == ojson.String && strings.TrimSpace(v.Str) != "" && !strings.Contains(v.Str, "://") && !strings.ContainsAny(v.Str, "\r\n\x00")
}

func missingViewTool(message string) bool {
	msg := strings.ToLower(truncate(message))
	return strings.Contains(msg, "unknown tool") || strings.Contains(msg, "tool not found") ||
		strings.Contains(msg, "no such tool") || strings.Contains(msg, "unsupported tool") ||
		strings.Contains(msg, "video_view not found") || strings.Contains(msg, "video_view is not available") ||
		strings.Contains(msg, "video_view is not supported")
}

// Body returns the validated extension request for another CPA.
func (v ViewRequest) Body() *bytes.Reader { return bytes.NewReader(v.raw) }

// ViewMedia reads exactly one page from a previously finalized ChatGPT file.
func (r Remote) ViewMedia(ctx context.Context, fileID string, view ViewRequest) (*ojson.Doc, error) {
	if err := r.checkAuth(); err != nil {
		return nil, err
	}
	if !validFileID(fileID) || len(view.raw) == 0 || strings.TrimSpace(r.AccountID) == "" {
		return nil, errInvalidView
	}
	args := ojson.NewDoc(view.raw)
	if err := args.Set("source_ref", fileURIPrefix+fileID); err != nil {
		return nil, err
	}
	result, err := r.callVideoView(ctx, args)
	if err != nil {
		return nil, err
	}
	return view.page(ctx, fileID, result, r.Token, r.AccountID)
}
