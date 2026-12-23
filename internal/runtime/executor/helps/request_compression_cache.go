package helps

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"time"

	internalcache "github.com/router-for-me/CLIProxyAPI/v8/internal/cache"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

const (
	requestCompressionCacheCapacity = 1024
	requestCompressionCacheTTL      = 24 * time.Hour
	requestCompressionKVKeyPrefix   = "reqcomp:v1:"
)

type requestCompressionCacheEntry struct {
	Encoding  string    `json:"encoding"`
	UpdatedAt time.Time `json:"updated_at"`
}

type requestCompressionCapabilityCache struct {
	lru *internalcache.BoundedLRU[string, requestCompressionCacheEntry]

	clockMu sync.RWMutex
	nowFunc func() time.Time

	writeMu sync.Mutex
	pending map[string]requestCompressionCacheEntry
	persist func(string, requestCompressionCacheEntry)
}

func newRequestCompressionCapabilityCache() *requestCompressionCapabilityCache {
	return &requestCompressionCapabilityCache{
		lru:     internalcache.NewBoundedLRU[string, requestCompressionCacheEntry](requestCompressionCacheCapacity, nil),
		nowFunc: time.Now,
		persist: func(key string, entry requestCompressionCacheEntry) {
			kvstore.KVSetJSONBestEffort(context.Background(), key, entry, requestCompressionCacheTTL)
		},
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
	if entry, ok := c.lru.Get(endpointKey); ok && validCachedCompressionEntry(entry, now) {
		return entry.Encoding, true
	}
	// The LRU may evict a key before its latest update reaches KV.
	key := requestCompressionKVKey(endpointKey)
	c.writeMu.Lock()
	pending, queued := c.pending[key]
	c.writeMu.Unlock()
	if queued && validCachedCompressionEntry(pending, now) {
		return pending.Encoding, true
	}
	var persisted requestCompressionCacheEntry
	_, found := kvstore.KVGetJSONBestEffort(ctx, key, &persisted)
	return c.mergePersisted(endpointKey, key, persisted, found)
}

// A concurrent probe may have updated the LRU or its pending write while KV was being read.
func (c *requestCompressionCapabilityCache) mergePersisted(endpointKey, key string, persisted requestCompressionCacheEntry, found bool) (string, bool) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	now := c.now()
	if entry, ok := c.lru.Get(endpointKey); ok && validCachedCompressionEntry(entry, now) {
		return entry.Encoding, true
	}
	if entry, ok := c.pending[key]; ok && validCachedCompressionEntry(entry, now) {
		return entry.Encoding, true
	}
	if found && validCachedCompressionEntry(persisted, now) {
		persisted.Encoding = normalizeCachedCompressionEncoding(persisted.Encoding)
		c.lru.Set(endpointKey, persisted)
		return persisted.Encoding, true
	}
	return "", false
}

func (c *requestCompressionCapabilityCache) set(endpointKey, encoding string) {
	if endpointKey == "" {
		return
	}
	encoding = normalizeCachedCompressionEncoding(encoding)
	if encoding == "" {
		return
	}
	key := requestCompressionKVKey(endpointKey)
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	entry := requestCompressionCacheEntry{Encoding: encoding, UpdatedAt: c.now().UTC()}
	c.lru.Set(endpointKey, entry)

	// One short-lived writer per cache. Coalesce pending updates by hashed key;
	// a slow store may drop new keys but must never hold up a response body.
	if c.pending == nil {
		c.pending = map[string]requestCompressionCacheEntry{key: entry}
		go c.flush(key, entry)
	} else if _, queued := c.pending[key]; queued || len(c.pending) < requestCompressionCacheCapacity {
		c.pending[key] = entry
	}
}

func (c *requestCompressionCapabilityCache) flush(key string, entry requestCompressionCacheEntry) {
	for {
		c.persist(key, entry)
		c.writeMu.Lock()
		if c.pending[key] == entry {
			delete(c.pending, key)
		}
		if len(c.pending) == 0 {
			c.pending = nil
			c.writeMu.Unlock()
			return
		}
		for key, entry = range c.pending {
			break
		}
		c.writeMu.Unlock()
	}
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
