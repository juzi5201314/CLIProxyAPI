package helps

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
	internalcache "github.com/router-for-me/CLIProxyAPI/v8/internal/cache"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

const (
	requestCompressionMinBytes      = 1024
	requestCompressionCacheCapacity = 1024
	requestCompressionCacheTTL      = 24 * time.Hour
	requestCompressionKVKeyPrefix   = "reqcomp:v1:"
	requestCompressionPeekLimit     = 16 << 10
	requestCompressionDrainLimit    = 64 << 10
)

type requestCompressionCacheEntry struct {
	Encoding  string    `json:"encoding"`
	UpdatedAt time.Time `json:"updated_at"`
}

type requestCompressionCapabilityCache struct {
	lru *internalcache.BoundedLRU[string, requestCompressionCacheEntry]

	clockMu sync.RWMutex
	nowFunc func() time.Time
}

func newRequestCompressionCapabilityCache() *requestCompressionCapabilityCache {
	return &requestCompressionCapabilityCache{
		lru:     internalcache.NewBoundedLRU[string, requestCompressionCacheEntry](requestCompressionCacheCapacity, nil),
		nowFunc: time.Now,
	}
}

func (c *requestCompressionCapabilityCache) now() time.Time {
	c.clockMu.RLock()
	fn := c.nowFunc
	c.clockMu.RUnlock()
	if fn == nil {
		return time.Now()
	}
	return fn()
}

func (c *requestCompressionCapabilityCache) setClock(fn func() time.Time) {
	c.clockMu.Lock()
	if fn == nil {
		c.nowFunc = time.Now
	} else {
		c.nowFunc = fn
	}
	c.clockMu.Unlock()
}

func (c *requestCompressionCapabilityCache) reset() {
	c.lru.Purge()
}

func (c *requestCompressionCapabilityCache) get(ctx context.Context, endpointKey string) (string, bool) {
	if endpointKey == "" {
		return "", false
	}
	now := c.now()
	if entry, ok := c.lru.Get(endpointKey); ok {
		if validCachedCompressionEntry(entry, now) {
			return entry.Encoding, true
		}
		c.lru.Delete(endpointKey)
	}
	var persisted requestCompressionCacheEntry
	if _, found := kvstore.KVGetJSONBestEffort(ctx, requestCompressionKVKey(endpointKey), &persisted); found {
		if validCachedCompressionEntry(persisted, now) {
			c.lru.Set(endpointKey, persisted)
			return persisted.Encoding, true
		}
	}
	return "", false
}

func (c *requestCompressionCapabilityCache) set(ctx context.Context, endpointKey, encoding string) {
	if endpointKey == "" {
		return
	}
	encoding = normalizeCachedCompressionEncoding(encoding)
	if encoding == "" {
		return
	}
	entry := requestCompressionCacheEntry{
		Encoding:  encoding,
		UpdatedAt: c.now().UTC(),
	}
	c.lru.Set(endpointKey, entry)
	kvstore.KVSetJSONBestEffort(ctx, requestCompressionKVKey(endpointKey), entry, requestCompressionCacheTTL)
}

func validCachedCompressionEntry(entry requestCompressionCacheEntry, now time.Time) bool {
	if normalizeCachedCompressionEncoding(entry.Encoding) == "" {
		return false
	}
	if entry.UpdatedAt.IsZero() {
		return false
	}
	age := now.Sub(entry.UpdatedAt)
	return age >= -time.Minute && age < requestCompressionCacheTTL
}

func normalizeCachedCompressionEncoding(encoding string) string {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case cliproxyauth.RequestCompressionZstd:
		return cliproxyauth.RequestCompressionZstd
	case cliproxyauth.RequestCompressionGzip:
		return cliproxyauth.RequestCompressionGzip
	case cliproxyauth.RequestCompressionNone:
		return cliproxyauth.RequestCompressionNone
	default:
		return ""
	}
}

func requestCompressionKVKey(endpointKey string) string {
	return requestCompressionKVKeyPrefix + kvstore.HashKeyPart(endpointKey)
}

var defaultRequestCompressionCache = newRequestCompressionCapabilityCache()

// ResetRequestCompressionCache clears the in-memory endpoint compression capability cache.
func ResetRequestCompressionCache() {
	defaultRequestCompressionCache.reset()
}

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

// requestCompressionEndpointKey builds the (origin, path) cache key for an upstream URL.
// Default scheme ports are stripped and Gemini/Vertex model-action paths normalize the model
// name segment (/models/{model}:{action} -> /models/*:{action}) so sibling models share one entry.
func requestCompressionEndpointKey(u *url.URL) string {
	if u == nil {
		return ""
	}
	host := strings.ToLower(strings.TrimSpace(u.Host))
	if host == "" {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme == "" {
		scheme = "https"
	}
	if scheme == "https" && strings.HasSuffix(host, ":443") {
		host = strings.TrimSuffix(host, ":443")
	} else if scheme == "http" && strings.HasSuffix(host, ":80") {
		host = strings.TrimSuffix(host, ":80")
	}
	path := normalizeCompressionEndpointPath(u.Path)
	return scheme + "://" + host + path
}

func normalizeCompressionEndpointPath(rawPath string) string {
	if rawPath == "" {
		return "/"
	}
	const marker = "/models/"
	idx := strings.Index(rawPath, marker)
	if idx < 0 {
		return rawPath
	}
	restStart := idx + len(marker)
	rest := rawPath[restStart:]
	nextSlash := strings.IndexByte(rest, '/')
	seg := rest
	suffix := ""
	if nextSlash >= 0 {
		seg = rest[:nextSlash]
		suffix = rest[nextSlash:]
	}
	colon := strings.IndexByte(seg, ':')
	if colon <= 0 {
		return rawPath
	}
	return rawPath[:restStart] + "*" + seg[colon:] + suffix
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

type restoredReadCloser struct {
	io.Reader
	closer io.Closer
}

func (r *restoredReadCloser) Close() error {
	if r == nil || r.closer == nil {
		return nil
	}
	return r.closer.Close()
}

func shouldFallbackOnTransportError(ctx context.Context, trip *httpTripTiming, err error) bool {
	if err == nil {
		return false
	}
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return false
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return false
	}
	if trip != nil && trip.attemptedDial() && !trip.wasConnAcquired() {
		return false
	}
	return true
}

func shouldProbeFallbackOnStatus(statusCode int) bool {
	if statusCode >= 200 && statusCode < 400 {
		return false
	}
	switch statusCode {
	case http.StatusUnauthorized,
		http.StatusPaymentRequired,
		http.StatusProxyAuthRequired,
		http.StatusTooManyRequests:
		return false
	default:
		return true
	}
}

func shouldCachedEncodingFallbackOnResponse(resp *http.Response) bool {
	if resp == nil {
		return false
	}
	if resp.StatusCode == http.StatusUnsupportedMediaType {
		return true
	}
	if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusForbidden {
		return false
	}
	if resp.Body == nil {
		return true
	}
	peeked, errRead := io.ReadAll(io.LimitReader(resp.Body, requestCompressionPeekLimit))
	resp.Body = &restoredReadCloser{
		Reader: io.MultiReader(bytes.NewReader(peeked), resp.Body),
		closer: resp.Body,
	}
	if errRead != nil {
		return false
	}
	return looksLikeEncodingRejection(resp.Header, peeked)
}

var encodingRejectionPhrases = []string{
	"content-encoding",
	"unsupported encoding",
	"unsupported content encoding",
	"cannot decompress",
	"failed to decompress",
	"failed to decode",
	"invalid gzip",
	"invalid zstd",
	"invalid json",
	"malformed json",
	"unexpected character",
	"invalid character",
	"unexpected end of json",
	"could not parse",
	"unable to parse",
	"json parse error",
}

func looksLikeEncodingRejection(header http.Header, bodySample []byte) bool {
	sample := bodySample
	if enc := strings.TrimSpace(header.Get("Content-Encoding")); enc != "" && !strings.EqualFold(enc, "identity") {
		if !isJSONContentType(header.Get("Content-Type")) {
			return true
		}
		if decoded, errDecode := DecodeResponseBody(io.NopCloser(bytes.NewReader(bodySample)), header); errDecode == nil {
			if plain, errRead := io.ReadAll(io.LimitReader(decoded, requestCompressionPeekLimit)); errRead == nil {
				sample = plain
			}
			_ = decoded.Close()
		}
	}
	trimmed := bytes.TrimSpace(sample)
	if len(trimmed) == 0 {
		return true
	}
	if trimmed[0] != '{' && trimmed[0] != '[' {
		return true
	}
	lower := strings.ToLower(string(trimmed))
	for _, phrase := range encodingRejectionPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// roundTripWithRequestCompression applies configured or auto-probed request body compression
// before executing tracked HTTP trips. It guarantees that any pre-existing Content-Encoding
// (such as Codex's legacy upstream compression) is preserved and observed without double-compressing.
func (t usageTTFTRoundTripper) roundTripWithRequestCompression(req *http.Request) (*http.Response, error) {
	if existingEnc := existingRequestContentEncoding(req); existingEnc != "" {
		resp, _, errTrip := t.executeSingleTrip(req)
		t.reporter.timing.recordRequestCompression(existingEnc, 0, req.ContentLength)
		return resp, errTrip
	}

	mode := ""
	if t.reporter != nil {
		mode = t.reporter.requestCompressionMode
	}
	if mode == "" || mode == cliproxyauth.RequestCompressionNone || !isRequestCompressionEligible(req) {
		resp, _, errTrip := t.executeSingleTrip(req)
		t.reporter.timing.recordRequestCompression("", 0, req.ContentLength)
		return resp, errTrip
	}

	// Fast-path skip when known Content-Length is below the compression threshold.
	if req.ContentLength >= 0 && req.ContentLength < requestCompressionMinBytes {
		resp, _, errTrip := t.executeSingleTrip(req)
		t.reporter.timing.recordRequestCompression("", 0, req.ContentLength)
		return resp, errTrip
	}

	rawBody, errRead := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if errRead != nil {
		return nil, errRead
	}
	if len(rawBody) < requestCompressionMinBytes {
		plainReq := buildAttemptRequest(req, rawBody, "")
		resp, _, errTrip := t.executeSingleTrip(plainReq)
		t.reporter.timing.recordRequestCompression("", 0, int64(len(rawBody)))
		return resp, errTrip
	}

	switch mode {
	case cliproxyauth.RequestCompressionZstd, cliproxyauth.RequestCompressionGzip:
		return t.roundTripForcedCompression(req, rawBody, mode)
	case cliproxyauth.RequestCompressionAuto:
		return t.roundTripAutoCompression(req, rawBody)
	default:
		plainReq := buildAttemptRequest(req, rawBody, "")
		resp, _, errTrip := t.executeSingleTrip(plainReq)
		t.reporter.timing.recordRequestCompression("", 0, int64(len(rawBody)))
		return resp, errTrip
	}
}

func (t usageTTFTRoundTripper) roundTripForcedCompression(req *http.Request, rawBody []byte, encoding string) (*http.Response, error) {
	compressed, ok := compressRequestBody(rawBody, encoding)
	if !ok {
		plainReq := buildAttemptRequest(req, rawBody, "")
		resp, _, errTrip := t.executeSingleTrip(plainReq)
		t.reporter.timing.recordRequestCompression("", 0, int64(len(rawBody)))
		return resp, errTrip
	}
	attemptReq := buildAttemptRequest(req, compressed, encoding)
	resp, _, errTrip := t.executeSingleTrip(attemptReq)
	t.reporter.timing.recordRequestCompression(encoding, int64(len(rawBody)), int64(len(compressed)))
	return resp, errTrip
}

func (t usageTTFTRoundTripper) roundTripAutoCompression(req *http.Request, rawBody []byte) (*http.Response, error) {
	ctx := req.Context()
	endpointKey := requestCompressionEndpointKey(req.URL)
	if cached, hit := defaultRequestCompressionCache.get(ctx, endpointKey); hit {
		if cached == cliproxyauth.RequestCompressionNone {
			plainReq := buildAttemptRequest(req, rawBody, "")
			resp, _, errTrip := t.executeSingleTrip(plainReq)
			t.reporter.timing.recordRequestCompression("", 0, int64(len(rawBody)))
			return resp, errTrip
		}
		return t.roundTripCachedCompression(req, rawBody, endpointKey, cached)
	}

	// Cache miss: optimistic ladder zstd -> gzip -> plaintext (identity).
	for _, candidate := range []string{cliproxyauth.RequestCompressionZstd, cliproxyauth.RequestCompressionGzip} {
		compressed, ok := compressRequestBody(rawBody, candidate)
		if !ok {
			// Incompressible payload: send plaintext without polluting the capability cache.
			plainReq := buildAttemptRequest(req, rawBody, "")
			resp, _, errTrip := t.executeSingleTrip(plainReq)
			t.reporter.timing.recordRequestCompression("", 0, int64(len(rawBody)))
			return resp, errTrip
		}

		attemptReq := buildAttemptRequest(req, compressed, candidate)
		resp, trip, errTrip := t.executeSingleTrip(attemptReq)
		if errTrip != nil {
			if !shouldFallbackOnTransportError(ctx, trip, errTrip) {
				t.reporter.timing.recordRequestCompression(candidate, int64(len(rawBody)), int64(len(compressed)))
				return nil, errTrip
			}
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			defaultRequestCompressionCache.set(ctx, endpointKey, candidate)
			t.reporter.timing.recordRequestCompression(candidate, int64(len(rawBody)), int64(len(compressed)))
			return resp, nil
		}
		if !shouldProbeFallbackOnStatus(resp.StatusCode) {
			t.reporter.timing.recordRequestCompression(candidate, int64(len(rawBody)), int64(len(compressed)))
			return resp, nil
		}
		discardAndCloseBody(resp.Body)
	}

	plainReq := buildAttemptRequest(req, rawBody, "")
	resp, _, errTrip := t.executeSingleTrip(plainReq)
	t.reporter.timing.recordRequestCompression("", 0, int64(len(rawBody)))
	if errTrip == nil && resp != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		defaultRequestCompressionCache.set(ctx, endpointKey, cliproxyauth.RequestCompressionNone)
	}
	return resp, errTrip
}

func (t usageTTFTRoundTripper) roundTripCachedCompression(req *http.Request, rawBody []byte, endpointKey, cachedEncoding string) (*http.Response, error) {
	ctx := req.Context()
	compressed, ok := compressRequestBody(rawBody, cachedEncoding)
	if !ok {
		plainReq := buildAttemptRequest(req, rawBody, "")
		resp, _, errTrip := t.executeSingleTrip(plainReq)
		t.reporter.timing.recordRequestCompression("", 0, int64(len(rawBody)))
		return resp, errTrip
	}

	attemptReq := buildAttemptRequest(req, compressed, cachedEncoding)
	resp, trip, errTrip := t.executeSingleTrip(attemptReq)
	if errTrip != nil {
		if !shouldFallbackOnTransportError(ctx, trip, errTrip) {
			t.reporter.timing.recordRequestCompression(cachedEncoding, int64(len(rawBody)), int64(len(compressed)))
			return nil, errTrip
		}
	} else if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		t.reporter.timing.recordRequestCompression(cachedEncoding, int64(len(rawBody)), int64(len(compressed)))
		return resp, nil
	} else if !shouldCachedEncodingFallbackOnResponse(resp) {
		t.reporter.timing.recordRequestCompression(cachedEncoding, int64(len(rawBody)), int64(len(compressed)))
		return resp, nil
	} else {
		discardAndCloseBody(resp.Body)
	}

	// One-shot plaintext fallback for cached encoding rejections (e.g. large-body gateway limits).
	plainReq := buildAttemptRequest(req, rawBody, "")
	plainResp, _, plainErr := t.executeSingleTrip(plainReq)
	t.reporter.timing.recordRequestCompression("", 0, int64(len(rawBody)))
	if plainErr == nil && plainResp != nil && plainResp.StatusCode >= 200 && plainResp.StatusCode < 300 {
		defaultRequestCompressionCache.set(ctx, endpointKey, cliproxyauth.RequestCompressionNone)
	}
	return plainResp, plainErr
}
