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
	// Cap the request zstd window at 1 MiB with lower encoder memory (matching
	// response_compression.go). The default 8 MiB window pins ~18 MB per
	// concurrent encoder state, whereas 1 MiB cuts steady-state heap by ~8x
	// with negligible compression-ratio loss on API JSON payloads.
	requestZstdWindowSize = 1 << 20
)

var (
	// Separate sync.Pools keep block EncodeAll state (e.encoders) and streaming
	// Reset/WriteTo state (e.state) independent so each pooled encoder allocates
	// only one internal match-finder state (~2 MB) and idle encoders are
	// reclaimable by GC.
	requestZstdBlockEncoderPool = sync.Pool{
		New: func() any {
			enc, err := zstd.NewWriter(
				nil,
				zstd.WithEncoderLevel(zstd.SpeedDefault),
				zstd.WithEncoderConcurrency(1),
				zstd.WithWindowSize(requestZstdWindowSize),
				zstd.WithLowerEncoderMem(true),
			)
			if err != nil {
				return nil
			}
			return enc
		},
	}

	requestZstdStreamWriterPool = sync.Pool{
		New: func() any {
			enc, err := zstd.NewWriter(
				nil,
				zstd.WithEncoderLevel(zstd.SpeedDefault),
				zstd.WithEncoderConcurrency(1),
				zstd.WithWindowSize(requestZstdWindowSize),
				zstd.WithLowerEncoderMem(true),
			)
			if err != nil {
				return nil
			}
			return enc
		},
	}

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

// CompressZstdWriterTo compresses w with a pooled low-memory zstd streaming
// writer and returns the compressed bytes when compression reduces payload size.
func CompressZstdWriterTo(w io.WriterTo, uncompressedLen int) ([]byte, bool, error) {
	if w == nil || uncompressedLen <= 0 {
		return nil, false, nil
	}
	enc, _ := requestZstdStreamWriterPool.Get().(*zstd.Encoder)
	if enc == nil {
		return nil, false, nil
	}
	var compressedBuf bytes.Buffer
	if uncompressedLen > 0 {
		compressedBuf.Grow(uncompressedLen / 2)
	}
	enc.Reset(&compressedBuf)
	_, errWrite := w.WriteTo(enc)
	errClose := enc.Close()
	enc.Reset(io.Discard)
	requestZstdStreamWriterPool.Put(enc)
	if errClose != nil {
		return nil, false, errClose
	}
	if errWrite != nil || compressedBuf.Len() == 0 || compressedBuf.Len() >= uncompressedLen {
		return nil, false, nil
	}
	return compressedBuf.Bytes(), true, nil
}

func compressRequestBody(raw []byte, encoding string) ([]byte, bool) {
	if len(raw) < requestCompressionMinBytes {
		return nil, false
	}
	switch encoding {
	case cliproxyauth.RequestCompressionZstd:
		enc, _ := requestZstdBlockEncoderPool.Get().(*zstd.Encoder)
		if enc == nil {
			return nil, false
		}
		compressed := enc.EncodeAll(raw, make([]byte, 0, len(raw)/2))
		requestZstdBlockEncoderPool.Put(enc)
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

// encodingRejectionKind describes whether an upstream response rejected only the
// attempted Content-Encoding or rejected compressed request uploads in general.
type encodingRejectionKind uint8

const (
	encodingRejectionNone encodingRejectionKind = iota
	encodingRejectionCurrent
	encodingRejectionAll
)

// Only an encoding or un-decompressed body rejection permits replaying a potentially billable POST.
func (t requestCompressionTransport) encodingRejected(resp *http.Response, encoding string, raw []byte) encodingRejectionKind {
	if resp.StatusCode == http.StatusUnsupportedMediaType {
		return encodingRejectionCurrent
	}
	if (resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusForbidden) ||
		resp.Body == nil || resp.ContentLength > requestCompressionPeekLimit {
		return encodingRejectionNone
	}
	// Sampled bytes might belong to a discarded attempt. Commit their arrival
	// time only if this response will actually be returned to the executor.
	var firstRead time.Time
	probe := &usageTTFTReadCloser{ReadCloser: resp.Body, mark: func() { firstRead = time.Now() }}
	peeked, errRead := io.ReadAll(io.LimitReader(probe, requestCompressionPeekLimit+1))
	resp.Body = &restoredReadCloser{ReadCloser: resp.Body, prefix: peeked, err: errRead}
	if errRead == nil && len(peeked) <= requestCompressionPeekLimit {
		if kind := classifyEncodingRejection(resp.StatusCode, resp.Header, peeked, encoding, raw); kind != encodingRejectionNone {
			return kind
		}
	}
	if t.reporter != nil && !firstRead.IsZero() {
		t.reporter.observeTokenEventAt(!t.packetOnly, firstRead)
	}
	return encodingRejectionNone
}

func looksLikeEncodingRejection(header http.Header, sample []byte, encoding string) bool {
	return classifyEncodingRejection(http.StatusBadRequest, header, sample, encoding, nil) != encodingRejectionNone
}

func classifyEncodingRejection(statusCode int, header http.Header, sample []byte, encoding string, raw []byte) encodingRejectionKind {
	if enc := strings.TrimSpace(header.Get("Content-Encoding")); enc != "" && !strings.EqualFold(enc, "identity") {
		decoded, errDecode := DecodeResponseBody(io.NopCloser(bytes.NewReader(sample)), header)
		if errDecode != nil {
			return encodingRejectionNone
		}
		plain, errRead := io.ReadAll(io.LimitReader(decoded, requestCompressionPeekLimit+1))
		_ = decoded.Close()
		if errRead != nil || len(plain) > requestCompressionPeekLimit {
			return encodingRejectionNone
		}
		sample = plain
	}
	sample = bytes.TrimSpace(sample)
	if len(sample) == 0 {
		return encodingRejectionNone
	}
	// Validate the uncompressed request body lazily only when a 400 looks like a JSON parse failure.
	rawValidChecked := false
	rawValidJSON := false
	isRawValidJSON := func() bool {
		if statusCode != http.StatusBadRequest || len(raw) == 0 {
			return false
		}
		if !rawValidChecked {
			rawValidChecked = true
			rawValidJSON = ojson.ValidBytes(raw)
		}
		return rawValidJSON
	}
	if sample[0] != '{' && sample[0] != '[' {
		return classifyRejectionMessage(string(sample), encoding, isRawValidJSON)
	}
	// Do not match arbitrary request data echoed alongside an API error.
	if !ojson.ValidBytes(sample) {
		return encodingRejectionNone
	}
	switch ojson.GetBytesNoCopy(sample, "error.details.error_code").String() {
	case "request_body_encoding_unsupported", "request_body_encoding_invalid":
		return encodingRejectionCurrent
	}
	kind := encodingRejectionNone
	for _, path := range []string{"error", "error.code", "error.type", "error.message", "message", "detail", "code"} {
		node := ojson.GetBytesNoCopy(sample, path)
		if node.Type != ojson.String {
			continue
		}
		switch classifyRejectionMessage(node.String(), encoding, isRawValidJSON) {
		case encodingRejectionAll:
			return encodingRejectionAll
		case encodingRejectionCurrent:
			kind = encodingRejectionCurrent
		}
	}
	return kind
}

var blockedCompressedUpload = regexp.MustCompile(`(?i)^(?:<[^<>]+>\s*)*(?:waf )?blocked compressed upload(?:\s*</[^<>]+>)*$`)
var encodingErrorSeparators = strings.NewReplacer("-", " ", "_", " ", ":", " ", "'", "", `"`, "")

// jsonBodyParseError matches whole-body JSON parse errors returned when an upstream
// attempts to parse a compressed binary body without honoring Content-Encoding.
// It is only consulted for HTTP 400 responses when the original uncompressed body is valid JSON.
var jsonBodyParseError = regexp.MustCompile(`^(?:invalid json(?: (?:body|payload|request|request body))?|malformed json(?: (?:body|payload|request|request body))?|invalid request (?:body )?json|malformed request json|bad json|json (?:parse|parsing|decode|decoding|syntax) error(?: .*)?|jsondecodeerror(?: .*)?|error (?:parsing|decoding) (?:the )?(?:json|json body|request body|request json)|(?:we )?(?:could not|cannot|unable to|failed to) (?:parse|decode) (?:the )?(?:json|json body|request body|request payload)(?: of your request| as json)?|(?:request )?body (?:is not valid|must be valid|must be) (?:a )?json(?: object)?|unexpected end of json(?: input)?|invalid character .* looking for beginning of value|unexpected token .* in json at position 0|expecting value line 1 column 1.*|failed to deserialize the json body(?: .*)?|(?:request )?(?:body )?decoding error)$`)

// jsonBodyParseDetailError matches parser errors that append syntax details after a colon,
// while excluding business errors such as "failed to decode request body: invalid image".
var jsonBodyParseDetailError = regexp.MustCompile(`^(?:invalid json|malformed json|(?:could not|cannot|unable to|failed to) (?:parse|decode) (?:the )?(?:json(?: body)?|request body)(?: as json)?|error (?:parsing|decoding) (?:the )?(?:json(?: body)?|request body))\s*:\s*(?:invalid character|unexpected (?:token|character|byte|end|eof)|syntax error|expected value|expecting value|invalid (?:byte|utf[- ]?8|non[- ]?ascii|control character)|line 1 column 1|at position 0)\b`)

func classifyRejectionMessage(message, encoding string, isRawValidJSON func() bool) encodingRejectionKind {
	if blockedCompressedUpload.MatchString(message) {
		return encodingRejectionAll
	}
	rawLower := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(message), "."))
	// Match a whole error or code, never a model name or attachment error
	// containing e.g. "unsupported-gzip". Named encodings must match this trip.
	normalized := encodingErrorSeparators.Replace(rawLower)
	normalized = strings.Join(strings.Fields(normalized), " ")
	if isExplicitEncodingRejection(normalized, encoding) {
		return encodingRejectionCurrent
	}
	if isRawValidJSON != nil && isRawValidJSON() {
		if jsonBodyParseError.MatchString(normalized) || jsonBodyParseDetailError.MatchString(rawLower) {
			return encodingRejectionCurrent
		}
	}
	return encodingRejectionNone
}

func isExplicitEncodingRejection(message, encoding string) bool {
	switch message {
	case "unsupported content encoding", "unsupported request encoding", "invalid content encoding",
		"content encoding not supported", "content encoding is not supported", "request compression not supported",
		"cannot decompress request", "cannot decompress request body", "failed to decompress request", "failed to decompress request body",
		"unable to decompress request", "unable to decompress request body",
		"decompression failed", "request decompression failed", "request body decompression failed",
		"malformed compressed request", "malformed compressed request body",
		"invalid compressed request", "invalid compressed request body",
		"unsupported content encoding " + encoding, "unsupported request encoding " + encoding, "invalid content encoding " + encoding,
		"unsupported encoding " + encoding, "unsupported " + encoding, encoding + " not supported", encoding + " is not supported",
		"content encoding " + encoding + " not supported", "content encoding " + encoding + " is not supported",
		encoding + " compression not supported", encoding + " request body not supported",
		"unsupported " + encoding + " request", "unsupported " + encoding + " request body",
		"malformed " + encoding, "malformed " + encoding + " body", "malformed " + encoding + " request", "malformed " + encoding + " request body",
		"invalid " + encoding, "invalid " + encoding + " body", "invalid " + encoding + " request", "invalid " + encoding + " request body",
		"corrupt " + encoding, "corrupt " + encoding + " body", "corrupt " + encoding + " request", "corrupt " + encoding + " request body",
		"corrupted " + encoding, "corrupted " + encoding + " body", "corrupted " + encoding + " request", "corrupted " + encoding + " request body",
		"cannot decompress " + encoding, "cannot decompress " + encoding + " body", "cannot decompress " + encoding + " request", "cannot decompress " + encoding + " request body",
		"failed to decompress " + encoding, "failed to decompress " + encoding + " body", "failed to decompress " + encoding + " request", "failed to decompress " + encoding + " request body",
		"unable to decompress " + encoding, "unable to decompress " + encoding + " body", "unable to decompress " + encoding + " request", "unable to decompress " + encoding + " request body",
		"failed to decode " + encoding, "failed to decode " + encoding + " body", "failed to decode " + encoding + " request", "failed to decode " + encoding + " request body":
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
	var cachedEncoding string
	if auto {
		endpointKey = requestCompressionEndpointKey(req.URL)
		cachedEncoding, cached = defaultRequestCompressionCache.get(req.Context(), endpointKey)
		switch {
		case cachedEncoding == cliproxyauth.RequestCompressionNone:
			return t.executeSingleTrip(req, 0)
		case cached && cachedEncoding == cliproxyauth.RequestCompressionZstd:
			// If a cached zstd endpoint stops accepting zstd, step down to gzip before plaintext.
			candidates = []string{cliproxyauth.RequestCompressionZstd, cliproxyauth.RequestCompressionGzip}
		case cached:
			candidates = []string{cachedEncoding}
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
			if !cached || encoding != cachedEncoding {
				defaultRequestCompressionCache.set(endpointKey, encoding)
			}
			return resp, nil
		}
		if req.Context().Err() != nil {
			return resp, nil
		}
		rejection := t.encodingRejected(resp, encoding, raw)
		if rejection == encodingRejectionNone {
			return resp, nil
		}
		discardAndCloseBody(resp.Body)
		if rejection == encodingRejectionAll {
			break
		}
	}

	// All attempted encodings were rejected. Cache identity only on success.
	resp, errTrip := t.executeSingleTrip(buildAttemptRequest(req, raw, ""), 0)
	if errTrip == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		defaultRequestCompressionCache.set(endpointKey, cliproxyauth.RequestCompressionNone)
	}
	return resp, errTrip
}
