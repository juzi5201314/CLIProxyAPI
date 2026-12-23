package helps

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/MoeForge/moego/regexp"
	"github.com/klauspost/compress/zstd"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

const (
	requestCompressionMinBytes   = 1024
	requestCompressionPeekLimit  = 16 << 10
	requestCompressionDrainLimit = 64 << 10
)

var (
	requestZstdEncoderOnce sync.Once
	requestZstdEncoder     *zstd.Encoder

	requestGzipWriterPool = sync.Pool{
		New: func() any {
			w, err := gzip.NewWriterLevel(io.Discard, gzip.DefaultCompression)
			if err != nil {
				return gzip.NewWriter(io.Discard)
			}
			return w
		},
	}
)

func getRequestZstdEncoder() *zstd.Encoder {
	requestZstdEncoderOnce.Do(func() {
		enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault))
		if err == nil {
			requestZstdEncoder = enc
		}
	})
	return requestZstdEncoder
}

func compressRequestBody(raw []byte, encoding string) ([]byte, bool) {
	if len(raw) < requestCompressionMinBytes {
		return nil, false
	}
	switch encoding {
	case cliproxyauth.RequestCompressionZstd:
		enc := getRequestZstdEncoder()
		if enc == nil {
			return nil, false
		}
		compressed := enc.EncodeAll(raw, make([]byte, 0, len(raw)/2))
		if len(compressed) == 0 || len(compressed) >= len(raw) {
			return nil, false
		}
		return compressed, true
	case cliproxyauth.RequestCompressionGzip:
		var buf bytes.Buffer
		buf.Grow(len(raw) / 2)
		gz := requestGzipWriterPool.Get().(*gzip.Writer)
		gz.Reset(&buf)
		_, errWrite := gz.Write(raw)
		errClose := gz.Close()
		gz.Reset(io.Discard)
		requestGzipWriterPool.Put(gz)
		if errWrite != nil || errClose != nil {
			return nil, false
		}
		compressed := buf.Bytes()
		if len(compressed) == 0 || len(compressed) >= len(raw) {
			return nil, false
		}
		return compressed, true
	default:
		return nil, false
	}
}

func existingRequestContentEncoding(req *http.Request) string {
	if req == nil || req.Header == nil {
		return ""
	}
	raw := strings.TrimSpace(req.Header.Get("Content-Encoding"))
	if raw == "" || strings.EqualFold(raw, "identity") {
		return ""
	}
	return strings.ToLower(raw)
}

func isJSONContentType(contentType string) bool {
	media := strings.ToLower(strings.TrimSpace(contentType))
	if idx := strings.IndexByte(media, ';'); idx >= 0 {
		media = strings.TrimSpace(media[:idx])
	}
	return media == "application/json" || strings.HasSuffix(media, "+json")
}

func isRequestCompressionEligible(req *http.Request) bool {
	if req == nil || req.URL == nil || req.URL.Host == "" {
		return false
	}
	if req.Body == nil || req.Body == http.NoBody {
		return false
	}
	switch req.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
	default:
		return false
	}
	if existingRequestContentEncoding(req) != "" {
		return false
	}
	return isJSONContentType(req.Header.Get("Content-Type"))
}

func buildAttemptRequest(base *http.Request, body []byte, encoding string) *http.Request {
	cloned := base.Clone(base.Context())
	if cloned.Header == nil {
		cloned.Header = make(http.Header)
	}
	cloned.Header.Del("Content-Length")
	if encoding != "" {
		cloned.Header.Set("Content-Encoding", encoding)
	} else {
		cloned.Header.Del("Content-Encoding")
	}
	cloned.TransferEncoding = nil
	cloned.ContentLength = int64(len(body))
	cloned.Body = io.NopCloser(bytes.NewReader(body))
	cloned.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	}
	return cloned
}

func discardAndCloseBody(body io.ReadCloser) {
	if body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(body, requestCompressionDrainLimit))
	_ = body.Close()
}

// Restore both sampled bytes and a possible read error for the caller.
type restoredReadCloser struct {
	io.ReadCloser
	prefix []byte
	err    error
}

func (r *restoredReadCloser) Read(p []byte) (int, error) {
	if len(r.prefix) > 0 {
		n := copy(p, r.prefix)
		r.prefix = r.prefix[n:]
		return n, nil
	}
	if r.err != nil {
		err := r.err
		r.err = nil
		return 0, err
	}
	return r.ReadCloser.Read(p)
}

// Only an explicit rejection permits replaying a potentially billable POST.
func (t requestCompressionTransport) encodingRejected(resp *http.Response, encoding string) bool {
	if resp.StatusCode == http.StatusUnsupportedMediaType {
		return true
	}
	if (resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusForbidden) ||
		resp.Body == nil || resp.ContentLength > requestCompressionPeekLimit {
		return false
	}
	// Sampled bytes might belong to a discarded attempt. Commit their arrival
	// time only if this response will actually be returned to the executor.
	var firstRead time.Time
	probe := &usageTTFTReadCloser{ReadCloser: resp.Body, mark: func() { firstRead = time.Now() }}
	peeked, errRead := io.ReadAll(io.LimitReader(probe, requestCompressionPeekLimit+1))
	resp.Body = &restoredReadCloser{ReadCloser: resp.Body, prefix: peeked, err: errRead}
	if errRead == nil && len(peeked) <= requestCompressionPeekLimit && looksLikeEncodingRejection(resp.Header, peeked, encoding) {
		return true
	}
	if t.reporter != nil && !firstRead.IsZero() {
		t.reporter.observeTokenEventAt(!t.packetOnly, firstRead)
	}
	return false
}

func looksLikeEncodingRejection(header http.Header, sample []byte, encoding string) bool {
	if enc := strings.TrimSpace(header.Get("Content-Encoding")); enc != "" && !strings.EqualFold(enc, "identity") {
		decoded, errDecode := DecodeResponseBody(io.NopCloser(bytes.NewReader(sample)), header)
		if errDecode != nil {
			return false
		}
		plain, errRead := io.ReadAll(io.LimitReader(decoded, requestCompressionPeekLimit+1))
		_ = decoded.Close()
		if errRead != nil || len(plain) > requestCompressionPeekLimit {
			return false
		}
		sample = plain
	}
	sample = bytes.TrimSpace(sample)
	if len(sample) == 0 {
		return false
	}
	if sample[0] != '{' && sample[0] != '[' {
		return encodingRejectionMessage(string(sample), encoding)
	}
	// Do not match arbitrary request data echoed alongside an API error.
	if !ojson.ValidBytes(sample) {
		return false
	}
	switch ojson.GetBytesNoCopy(sample, "error.details.error_code").String() {
	case "request_body_encoding_unsupported", "request_body_encoding_invalid":
		return true
	}
	for _, path := range []string{"error", "error.code", "error.type", "error.message", "message", "detail", "code"} {
		if node := ojson.GetBytesNoCopy(sample, path); node.Type == ojson.String && encodingRejectionMessage(node.String(), encoding) {
			return true
		}
	}
	return false
}

var blockedCompressedUpload = regexp.MustCompile(`(?i)^(?:<[^<>]+>\s*)*(?:waf )?blocked compressed upload(?:\s*</[^<>]+>)*$`)
var encodingErrorSeparators = strings.NewReplacer("-", " ", "_", " ", ":", " ", "'", "", `"`, "")

func encodingRejectionMessage(message, encoding string) bool {
	if blockedCompressedUpload.MatchString(message) {
		return true
	}
	// Match a whole error or code, never a model name or attachment error
	// containing e.g. "unsupported-gzip". Named encodings must match this trip.
	message = encodingErrorSeparators.Replace(strings.ToLower(strings.TrimSuffix(message, ".")))
	message = strings.Join(strings.Fields(message), " ")
	switch message {
	case "unsupported content encoding", "unsupported request encoding", "invalid content encoding",
		"content encoding not supported", "content encoding is not supported", "request compression not supported",
		"cannot decompress request", "cannot decompress request body", "failed to decompress request", "failed to decompress request body",
		"unsupported content encoding " + encoding, "unsupported request encoding " + encoding, "invalid content encoding " + encoding,
		"unsupported encoding " + encoding, "unsupported " + encoding, encoding + " not supported", encoding + " is not supported",
		"content encoding " + encoding + " not supported", "content encoding " + encoding + " is not supported":
		return true
	}
	return false
}

type requestCompressionTransport struct {
	base       http.RoundTripper
	mode       string
	reporter   *UsageReporter
	packetOnly bool
}

// WithRequestCompression applies credential compression without creating a usage
// report. Clients wrapped by TrackHTTPClient already include this transport.
func WithRequestCompression(client *http.Client, auth *cliproxyauth.Auth) *http.Client {
	mode := auth.RequestCompressionMode()
	if client == nil || mode == "" || mode == cliproxyauth.RequestCompressionNone {
		return client
	}
	return requestCompressionTransport{mode: mode}.wrap(client)
}

func (t requestCompressionTransport) wrap(client *http.Client) *http.Client {
	wrapped := *client
	t.base = client.Transport
	if t.base == nil {
		t.base = http.DefaultTransport
	}
	wrapped.Transport = t
	return &wrapped
}

func (t requestCompressionTransport) roundTripWithRequestCompression(req *http.Request) (*http.Response, error) {
	if t.mode == "" || t.mode == cliproxyauth.RequestCompressionNone || !isRequestCompressionEligible(req) ||
		(req.ContentLength >= 0 && req.ContentLength < requestCompressionMinBytes) {
		return t.executeSingleTrip(req, 0)
	}

	auto := t.mode == cliproxyauth.RequestCompressionAuto
	candidates := []string{t.mode}
	var endpointKey string
	var cached bool
	if auto {
		endpointKey = requestCompressionEndpointKey(req.URL)
		var encoding string
		encoding, cached = defaultRequestCompressionCache.get(req.Context(), endpointKey)
		switch {
		case encoding == cliproxyauth.RequestCompressionNone:
			return t.executeSingleTrip(req, 0)
		case cached:
			candidates = []string{encoding}
		default:
			candidates = []string{cliproxyauth.RequestCompressionZstd, cliproxyauth.RequestCompressionGzip}
		}
	}

	raw, errRead := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if errRead != nil {
		return nil, errRead
	}
	for _, encoding := range candidates {
		compressed, ok := compressRequestBody(raw, encoding)
		if !ok {
			// Incompressible payloads reveal nothing about endpoint capabilities.
			return t.executeSingleTrip(buildAttemptRequest(req, raw, ""), 0)
		}
		attempt := buildAttemptRequest(req, compressed, encoding)
		resp, errTrip := t.executeSingleTrip(attempt, int64(len(raw)))
		if errTrip != nil || !auto {
			return resp, errTrip
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if !cached {
				defaultRequestCompressionCache.set(endpointKey, encoding)
			}
			return resp, nil
		}
		if req.Context().Err() != nil || !t.encodingRejected(resp, encoding) {
			return resp, nil
		}
		discardAndCloseBody(resp.Body)
	}

	// All attempted encodings were rejected. Cache identity only on success.
	resp, errTrip := t.executeSingleTrip(buildAttemptRequest(req, raw, ""), 0)
	if errTrip == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		defaultRequestCompressionCache.set(endpointKey, cliproxyauth.RequestCompressionNone)
	}
	return resp, errTrip
}
