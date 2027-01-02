// Package pluginwire scopes read-only translation inputs to one stream attempt.
package pluginwire

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/json"
)

type attemptKey struct{}
type attempt struct {
	mu                                  sync.Mutex
	original, translated, first, second []byte
	closed                              bool

	jsonFrom, jsonTo, jsonModel string
	jsonStream                  bool
	jsonOrig, jsonTrans         []byte
	jsonPrefixLen               int
	jsonBuf                     []byte
	jsonInUse                   bool
}

type responseTransformPrefix struct {
	FromFormat        string
	ToFormat          string
	Model             string
	Stream            bool
	OriginalRequest   []byte
	TranslatedRequest []byte
}

func noopRelease() {}

func WithAttempt(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	a := new(attempt)
	context.AfterFunc(ctx, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.closed = true
		a.original = nil
		a.translated = nil
		a.first = nil
		a.second = nil
		a.jsonOrig = nil
		a.jsonTrans = nil
		a.jsonPrefixLen = 0
		if !a.jsonInUse {
			a.jsonBuf = nil
		}
	})
	return context.WithValue(ctx, attemptKey{}, a)
}
func same(a, b []byte) bool {
	return len(a) == len(b) && (len(a) == 0 && (a == nil) == (b == nil) || len(a) > 0 && &a[0] == &b[0])
}
func snapshot(a, b []byte) ([]byte, []byte) {
	x := bytes.Clone(a)
	if same(a, b) {
		return x, x
	}
	return x, bytes.Clone(b)
}

// RequestPair expects immutable inputs from the stream translator. Replacing either source invalidates the pair.
func RequestPair(ctx context.Context, original, translated []byte) ([]byte, []byte) {
	var a *attempt
	if ctx != nil {
		a, _ = ctx.Value(attemptKey{}).(*attempt)
	}
	if a == nil {
		return snapshot(original, translated)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return snapshot(original, translated)
	}
	if !same(a.original, original) || !same(a.translated, translated) {
		a.original, a.translated = original, translated
		a.first, a.second = snapshot(original, translated)
	}
	return a.first, a.second
}

func buildResponseTransformPrefix(fromFormat, toFormat, model string, stream bool, original, translated []byte, tailHint int) ([]byte, error) {
	raw, err := json.Marshal(responseTransformPrefix{
		FromFormat:        fromFormat,
		ToFormat:          toFormat,
		Model:             model,
		Stream:            stream,
		OriginalRequest:   original,
		TranslatedRequest: translated,
	})
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || raw[len(raw)-1] != '}' {
		return nil, fmt.Errorf("unexpected response transform JSON prefix")
	}
	const bodyKey = `,"Body":`
	if tailHint < 4096 {
		tailHint = 4096
	}
	out := make([]byte, 0, len(raw)-1+len(bodyKey)+tailHint)
	out = append(out, raw[:len(raw)-1]...)
	out = append(out, bodyKey...)
	return out, nil
}

func encodedBodyTailLen(body []byte) int {
	if body == nil {
		return len("null}")
	}
	return base64.StdEncoding.EncodedLen(len(body)) + 3
}

func appendResponseTransformBody(dst, body []byte) []byte {
	if body == nil {
		return append(dst, "null}"...)
	}
	encodedLen := base64.StdEncoding.EncodedLen(len(body))
	dst = slices.Grow(dst, encodedLen+3)
	dst = append(dst, '"')
	start := len(dst)
	dst = dst[:start+encodedLen]
	base64.StdEncoding.Encode(dst[start:], body)
	dst = append(dst, `"}`...)
	return dst
}

func encodeResponseTransformJSON(fromFormat, toFormat, model string, stream bool, original, translated, body []byte) ([]byte, error) {
	tailLen := encodedBodyTailLen(body)
	prefix, err := buildResponseTransformPrefix(fromFormat, toFormat, model, stream, original, translated, tailLen)
	if err != nil {
		return nil, err
	}
	return appendResponseTransformBody(prefix, body), nil
}

// AcquireResponseTransformJSON builds the ABI v1 JSON payload for a
// ResponseTransformRequest. On streaming attempts carrying non-empty request
// bodies, it caches the invariant marshaled prefix on the attempt context so
// subsequent stream chunks only base64-encode Body without re-encoding or
// re-allocating OriginalRequest and TranslatedRequest.
//
// Callers must invoke the returned release callback once the slice is no longer
// read by the caller or any background goroutine.
func AcquireResponseTransformJSON(
	ctx context.Context,
	fromFormat, toFormat, model string,
	stream bool,
	original, translated, body []byte,
) ([]byte, func(), error) {
	var a *attempt
	if ctx != nil && stream && (len(original) > 0 || len(translated) > 0) {
		a, _ = ctx.Value(attemptKey{}).(*attempt)
	}
	if a == nil {
		raw, err := encodeResponseTransformJSON(fromFormat, toFormat, model, stream, original, translated, body)
		return raw, noopRelease, err
	}

	tailLen := encodedBodyTailLen(body)

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		raw, err := encodeResponseTransformJSON(fromFormat, toFormat, model, stream, original, translated, body)
		return raw, noopRelease, err
	}

	cacheHit := a.jsonPrefixLen > 0 &&
		a.jsonFrom == fromFormat &&
		a.jsonTo == toFormat &&
		a.jsonModel == model &&
		a.jsonStream == stream &&
		same(a.jsonOrig, original) &&
		same(a.jsonTrans, translated)

	if !cacheHit {
		if a.jsonInUse {
			// A concurrent caller still owns a.jsonBuf; encode independently without clobbering it.
			a.mu.Unlock()
			raw, err := encodeResponseTransformJSON(fromFormat, toFormat, model, stream, original, translated, body)
			return raw, noopRelease, err
		}
		prefix, err := buildResponseTransformPrefix(fromFormat, toFormat, model, stream, original, translated, tailLen)
		if err != nil {
			a.mu.Unlock()
			return nil, noopRelease, err
		}
		a.jsonFrom = fromFormat
		a.jsonTo = toFormat
		a.jsonModel = model
		a.jsonStream = stream
		a.jsonOrig = original
		a.jsonTrans = translated
		a.jsonPrefixLen = len(prefix)
		a.jsonBuf = prefix
	}

	if a.jsonInUse {
		prefixCopy := make([]byte, a.jsonPrefixLen, a.jsonPrefixLen+tailLen)
		copy(prefixCopy, a.jsonBuf[:a.jsonPrefixLen])
		a.mu.Unlock()
		return appendResponseTransformBody(prefixCopy, body), noopRelease, nil
	}

	a.jsonInUse = true
	a.jsonBuf = appendResponseTransformBody(a.jsonBuf[:a.jsonPrefixLen], body)
	payload := a.jsonBuf
	a.mu.Unlock()

	var released atomic.Bool
	release := func() {
		if !released.CompareAndSwap(false, true) {
			return
		}
		a.mu.Lock()
		a.jsonInUse = false
		if a.closed {
			a.jsonBuf = nil
		}
		a.mu.Unlock()
	}
	return payload, release, nil
}
