package helps

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/MoeForge/moego/ojson"
	"github.com/MoeForge/moego/regexp"
	"github.com/google/uuid"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

const (
	codexSessionRotationTTL = 24 * time.Hour
	// codexSessionRotationMaxEntries bounds in-memory session rotation state to
	// avoid unbounded growth under high-cardinality client session IDs.
	codexSessionRotationMaxEntries = 4096
	codexSessionTurnLimitMaxBytes  = 512
	codexSessionTurnLimitMaxRunes  = 1000
	codexSessionTurnLimitMaxRetry  = 2
)

var (
	codexSessionLimitSpaceRe      = regexp.MustCompile(`\s+`)
	codexSessionLimitNegRe        = regexp.MustCompile(`(?:\btokens?\b|context[\s_-]?length|context[\s_-]?window|maximum[\s_-]?context|context\s+too\s+(?:large|long)|context[\s_-]?size|prompt\s+too\s+long|上下文(?:长度|窗口|过长|超出|大小)|输入(?:过长|长度)|character|chars?\b|bytes?\b|字符|字节|rate[\s_-]?limit|\brpm\b|\btpm\b|\bqps\b|每分钟|每秒|每小时|每日|每天|今日|当日|本周|本月|频率|限流|频繁|quota|billing|insufficient|balance|credit|余额|额度|积分|欠费|api[\s_-]?key|密钥|账户|账号|\baccount\b|concurrent|simultaneous|in-flight|active\s+request|already\s+running|并发|tool[\s_-]?calls?|function[\s_-]?calls?|工具调用|previous_response_id|encrypted_content|signature|签名|schema|parameter|参数|字段|格式|json\s+parse|messages?\s+(?:array|field|param|format|role|content|must\s+be|cannot\s+be|is\s+invalid|too\s+long|too\s+large))`)
	codexSessionLimitScopeRe      = regexp.MustCompile(`(?:会话|对话|聊天|线程|\b(?:session|conversation|thread|chat)\b)`)
	codexSessionLimitUnitRe       = regexp.MustCompile(`(?:轮次?|回合|调用|请求|回复|响应|问答|消息|交互|次数|\b(?:turns?|rounds?|calls?|requests?|replies|reply|responses?|messages?|invocations?|interactions?|iterations?|exchanges?)\b)`)
	codexSessionLimitSignalRe     = regexp.MustCompile(`(?:上限|限制|超限|超过|超出|最大|最多|已满|(?:已达|达到|到达)\s*\d+\s*(?:轮|次|回合|条)|\b(?:limit(?:ed)?|exceed(?:s|ed)?|maximum|max|too\s+many|over\s+the\s+limit|cap(?:ped)?|hit\s+the\s+limit)\b|\breached\s+(?:the\s+)?\d+\s+(?:turns?|rounds?|calls?|requests?|replies|responses?|messages?)\b)`)
	codexSessionLimitNewSessionRe = regexp.MustCompile(`(?:(?:新开|新建|开启新|重新开启|重新开始|重开|另开|切换|更换|创建新).{0,6}(?:会话|对话|窗口|线程)|\b(?:start|open|create|begin|switch\s+to)\s+(?:a\s+)?new\s+(?:session|conversation|chat|thread)\b)`)
)

var codexSessionRotationHeaderPriority = []string{
	"x-session-id",
	"session_id",
	"session-id",
	"thread-id",
	"x-codex-window-id",
	"conversation_id",
	"x-conversation-id",
	"x-thread-id",
	"x-session-affinity",
}

var codexSessionRotationHeaderSet = map[string]struct{}{
	"x-session-id":       {},
	"session_id":         {},
	"session-id":         {},
	"thread-id":          {},
	"x-codex-window-id":  {},
	"conversation_id":    {},
	"x-conversation-id":  {},
	"x-thread-id":        {},
	"x-session-affinity": {},
}

var codexSessionRotationBodyPaths = []string{
	"prompt_cache_key",
	"client_metadata.session_id",
	"client_metadata.thread_id",
	"client_metadata.x-codex-window-id",
	"session_id",
	"thread_id",
}

var codexSessionTurnMetadataPaths = []string{
	"session_id",
	"thread_id",
	"window_id",
	"prompt_cache_key",
}

var codexSessionLimitExcludedCodes = map[string]struct{}{
	"context_length_exceeded":        {},
	"context_too_large":              {},
	"string_above_max_length":        {},
	"previous_response_not_found":    {},
	"thinking_signature_invalid":     {},
	"invalid_encrypted_content":      {},
	"content_policy_violation":       {},
	"image_content_policy_violation": {},
	"cyber_policy":                   {},
	"cyber_policy_violation":         {},
	"bio_policy":                     {},
	"misalignment_policy_violation":  {},
	"invalid_prompt":                 {},
	"model_not_found":                {},
	"not_found":                      {},
	"invalid_api_key":                {},
	"unauthorized":                   {},
	"permission_denied":              {},
	"forbidden":                      {},
	"insufficient_quota":             {},
	"billing_hard_limit_reached":     {},
	"rate_limit_exceeded":            {},
	"turn_rate_limit_exceeded":       {},
	"model_at_capacity":              {},
	"model_is_at_capacity":           {},
	"server_is_overloaded":           {},
	"unsupported_parameter":          {},
	"missing_required_parameter":     {},
	"json_parse_error":               {},
	"invalid_json":                   {},
	"invalid_schema":                 {},
	"invalid_type":                   {},
}

var codexSessionLimitExplicitCodes = map[string]struct{}{
	"session_turn_limit":               {},
	"session_turn_limit_exceeded":      {},
	"session_call_limit":               {},
	"session_call_limit_exceeded":      {},
	"session_request_limit":            {},
	"session_request_limit_exceeded":   {},
	"session_requests_exceeded":        {},
	"conversation_turn_limit":          {},
	"conversation_turn_limit_exceeded": {},
	"max_turns_exceeded":               {},
	"max_session_turns":                {},
	"max_session_turns_exceeded":       {},
	"max_session_requests":             {},
	"max_session_requests_exceeded":    {},
	"turn_limit_exceeded":              {},
	"too_many_turns":                   {},
	"session_round_limit_exceeded":     {},
}

var codexSessionLimitExcludedTypes = map[string]struct{}{
	"authentication_error":        {},
	"permission_error":            {},
	"not_found_error":             {},
	"rate_limit_error":            {},
	"usage_limit_reached":         {},
	"service_unavailable_error":   {},
	"image_generation_user_error": {},
	"server_error":                {},
}

var codexSessionLimitExcludedParams = map[string]struct{}{
	"messages":              {},
	"input":                 {},
	"model":                 {},
	"tools":                 {},
	"tool_choice":           {},
	"temperature":           {},
	"top_p":                 {},
	"max_tokens":            {},
	"max_output_tokens":     {},
	"max_completion_tokens": {},
	"reasoning":             {},
	"instructions":          {},
	"stream":                {},
	"previous_response_id":  {},
	"metadata":              {},
	"response_format":       {},
	"parallel_tool_calls":   {},
	"service_tier":          {},
	"store":                 {},
}

type codexSessionRotationEntry struct {
	rotatedID string
	count     int
	lastUsed  time.Time
	expiresAt time.Time
}

type codexSessionRotationMapKey struct {
	scope     string
	originKey string
}

// CodexSessionRotator caches per-credential mappings from an original client
// session identity to its latest rotated upstream session UUID.
// Entry count is bounded by maxEntries with TTL expiration.
type CodexSessionRotator struct {
	mu         sync.Mutex
	entries    map[codexSessionRotationMapKey]codexSessionRotationEntry
	ttl        time.Duration
	maxEntries int
	now        func() time.Time
	newID      func() string
}

// NewCodexSessionRotator constructs a rotator with default bounds when values are non-positive.
func NewCodexSessionRotator(ttl time.Duration, maxEntries int, now func() time.Time, newID func() string) *CodexSessionRotator {
	if ttl <= 0 {
		ttl = codexSessionRotationTTL
	}
	if maxEntries <= 0 {
		maxEntries = codexSessionRotationMaxEntries
	}
	if now == nil {
		now = time.Now
	}
	if newID == nil {
		newID = uuid.NewString
	}
	return &CodexSessionRotator{
		entries:    make(map[codexSessionRotationMapKey]codexSessionRotationEntry),
		ttl:        ttl,
		maxEntries: maxEntries,
		now:        now,
		newID:      newID,
	}
}

// GlobalCodexSessionRotator holds process-wide rotated session mappings.
var GlobalCodexSessionRotator = NewCodexSessionRotator(codexSessionRotationTTL, codexSessionRotationMaxEntries, time.Now, uuid.NewString)

// Lookup returns the cached rotated session ID and refreshes its TTL if still valid.
func (r *CodexSessionRotator) Lookup(scope, originKey string) (string, bool) {
	if r == nil || scope == "" || originKey == "" {
		return "", false
	}
	k := codexSessionRotationMapKey{scope: scope, originKey: originKey}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	entry, ok := r.entries[k]
	if !ok || !entry.expiresAt.After(now) || entry.rotatedID == "" {
		if ok {
			delete(r.entries, k)
		}
		return "", false
	}
	entry.lastUsed = now
	entry.expiresAt = now.Add(r.ttl)
	r.entries[k] = entry
	return entry.rotatedID, true
}

// Acquire returns the active rotated session ID for (scope, originKey),
// proactively rotating to a fresh UUID once recorded successful requests reach maxTurns.
// It does not increment the counter; callers must invoke RecordSuccess when upstream succeeds (2xx).
func (r *CodexSessionRotator) Acquire(scope, originKey string, maxTurns int) (string, bool) {
	if r == nil || scope == "" || originKey == "" {
		return "", false
	}
	if maxTurns <= 0 {
		return r.Lookup(scope, originKey)
	}
	k := codexSessionRotationMapKey{scope: scope, originKey: originKey}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	entry, ok := r.entries[k]
	if !ok || !entry.expiresAt.After(now) {
		if ok {
			delete(r.entries, k)
		}
		return "", false
	}
	if entry.count >= maxTurns {
		nextID := r.newID()
		if nextID == "" || nextID == entry.rotatedID {
			nextID = uuid.NewString()
		}
		entry.rotatedID = nextID
		entry.count = 0
		entry.lastUsed = now
		entry.expiresAt = now.Add(r.ttl)
		r.entries[k] = entry
		return nextID, true
	}
	entry.lastUsed = now
	entry.expiresAt = now.Add(r.ttl)
	r.entries[k] = entry
	if entry.rotatedID != "" {
		return entry.rotatedID, true
	}
	return "", false
}

// RecordSuccess increments the count for the active session ID if it still matches usedID
// (empty usedID means the original unrotated session identity).
func (r *CodexSessionRotator) RecordSuccess(scope, originKey, usedID string) {
	if r == nil || scope == "" || originKey == "" {
		return
	}
	k := codexSessionRotationMapKey{scope: scope, originKey: originKey}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	entry, ok := r.entries[k]
	if !ok || !entry.expiresAt.After(now) {
		if usedID != "" {
			// Do not resurrect an expired rotated session ID.
			if ok {
				delete(r.entries, k)
			}
			return
		}
		if !ok && len(r.entries) >= r.maxEntries {
			r.evictLocked(now)
		}
		r.entries[k] = codexSessionRotationEntry{
			count:     1,
			lastUsed:  now,
			expiresAt: now.Add(r.ttl),
		}
		return
	}
	if entry.rotatedID != usedID {
		return
	}
	entry.count++
	entry.lastUsed = now
	entry.expiresAt = now.Add(r.ttl)
	r.entries[k] = entry
}

// Rotate advances the mapping for (scope, originKey) using compare-and-swap against
// failedID so concurrent failures on the same stale session ID converge on one new UUID.
// It returns (sessionID, freshlyCreated).
func (r *CodexSessionRotator) Rotate(scope, originKey, failedID string, maxTurns int) (string, bool) {
	if r == nil {
		return uuid.NewString(), true
	}
	if scope == "" || originKey == "" {
		return r.newID(), true
	}
	k := codexSessionRotationMapKey{scope: scope, originKey: originKey}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if entry, ok := r.entries[k]; ok && entry.expiresAt.After(now) {
		if failedID != "" && entry.rotatedID != "" && entry.rotatedID != failedID && (maxTurns <= 0 || entry.count < maxTurns) {
			entry.lastUsed = now
			entry.expiresAt = now.Add(r.ttl)
			r.entries[k] = entry
			return entry.rotatedID, false
		}
	} else if ok {
		delete(r.entries, k)
	}
	nextID := r.newID()
	if nextID == "" || nextID == failedID {
		nextID = uuid.NewString()
	}
	if _, exists := r.entries[k]; !exists && len(r.entries) >= r.maxEntries {
		r.evictLocked(now)
	}
	r.entries[k] = codexSessionRotationEntry{
		rotatedID: nextID,
		count:     0,
		lastUsed:  now,
		expiresAt: now.Add(r.ttl),
	}
	return nextID, true
}

func (r *CodexSessionRotator) evictLocked(now time.Time) {
	for key, entry := range r.entries {
		if !entry.expiresAt.After(now) {
			delete(r.entries, key)
		}
	}
	if len(r.entries) < r.maxEntries {
		return
	}
	var oldestKey codexSessionRotationMapKey
	var oldestTime time.Time
	first := true
	for key, entry := range r.entries {
		if first || entry.lastUsed.Before(oldestTime) {
			oldestKey = key
			oldestTime = entry.lastUsed
			first = false
		}
	}
	if !first {
		delete(r.entries, oldestKey)
	}
}

// CodexSessionRotationScope builds a secret-free scope hash for one credential.
func CodexSessionRotationScope(auth *cliproxyauth.Auth, baseURL, apiKey string) string {
	authID := ""
	if auth != nil {
		authID = strings.TrimSpace(auth.ID)
	}
	sum := sha256.Sum256([]byte(authID + "\x00" + strings.TrimSpace(baseURL) + "\x00" + strings.TrimSpace(apiKey)))
	return hex.EncodeToString(sum[:])
}

// CodexSessionRotationOrigin describes the session identity carried by an outbound attempt.
type CodexSessionRotationOrigin struct {
	Key                   string
	PrimaryValue          string
	Values                map[string]struct{}
	HasSessionHeader      bool
	HasBodyPromptCacheKey bool
	BodyFields            []string
}

func (o *CodexSessionRotationOrigin) recordValue(val string) {
	val = strings.TrimSpace(val)
	if val == "" {
		return
	}
	if o.Values == nil {
		o.Values = make(map[string]struct{}, 2)
	}
	o.Values[val] = struct{}{}
}

// ExtractCodexSessionRotationOrigin collects session identifiers from outbound headers,
// body fields, and turn metadata in stable priority order.
func ExtractCodexSessionRotationOrigin(headers http.Header, doc *ojson.Doc, ctxSessionID string) CodexSessionRotationOrigin {
	var origin CodexSessionRotationOrigin
	headerLower := make(map[string]string, len(headers))
	for name, values := range headers {
		lower := strings.ToLower(strings.TrimSpace(name))
		if _, isSession := codexSessionRotationHeaderSet[lower]; !isSession {
			continue
		}
		for _, value := range values {
			trimmed := strings.TrimSpace(value)
			if trimmed == "" {
				continue
			}
			origin.HasSessionHeader = true
			origin.recordValue(trimmed)
			if _, exists := headerLower[lower]; !exists {
				headerLower[lower] = trimmed
			}
		}
	}
	for _, name := range codexSessionRotationHeaderPriority {
		if val := headerLower[name]; val != "" && origin.Key == "" {
			origin.Key = "hdr:" + name + ":" + val
			origin.PrimaryValue = val
		}
	}

	if doc != nil {
		for _, path := range codexSessionRotationBodyPaths {
			res := doc.Get(path)
			if res.Type != ojson.String {
				continue
			}
			trimmed := strings.TrimSpace(res.String())
			if trimmed == "" {
				continue
			}
			origin.BodyFields = append(origin.BodyFields, path)
			if path == "prompt_cache_key" {
				origin.HasBodyPromptCacheKey = true
			}
			origin.recordValue(trimmed)
			if origin.Key == "" {
				origin.Key = "body:" + path + ":" + trimmed
				origin.PrimaryValue = trimmed
			}
		}
	}

	if meta := strings.TrimSpace(headerValueIgnoreCase(headers, "x-codex-turn-metadata")); meta != "" && ojson.Valid(meta) {
		for _, path := range codexSessionTurnMetadataPaths {
			res := ojson.Get(meta, path)
			if res.Type != ojson.String {
				continue
			}
			trimmed := strings.TrimSpace(res.String())
			if trimmed == "" {
				continue
			}
			origin.recordValue(trimmed)
			if origin.Key == "" {
				origin.Key = "meta:" + path + ":" + trimmed
				origin.PrimaryValue = trimmed
			}
		}
	}

	if origin.Key == "" {
		if trimmed := strings.TrimSpace(ctxSessionID); trimmed != "" {
			origin.Key = "ctx:" + trimmed
			origin.PrimaryValue = trimmed
			origin.recordValue(trimmed)
		}
	}
	return origin
}

// ApplyCodexSessionRotationBodyDoc applies rotatedID to existing session fields in doc.
// It runs before FinalizePayloadDoc so user payload rules remain the final semantic barrier.
func ApplyCodexSessionRotationBodyDoc(doc *ojson.Doc, origin CodexSessionRotationOrigin, rotatedID string) bool {
	if doc == nil || strings.TrimSpace(rotatedID) == "" {
		return false
	}
	rotatedID = strings.TrimSpace(rotatedID)
	changed := false
	hasPromptCacheKey := false
	for _, path := range origin.BodyFields {
		if path == "prompt_cache_key" {
			hasPromptCacheKey = true
		}
		if SetStringIfDifferentDoc(doc, path, rotatedID) {
			changed = true
		}
	}
	if !hasPromptCacheKey && (origin.HasBodyPromptCacheKey || !origin.HasSessionHeader) {
		if SetStringIfDifferentDoc(doc, "prompt_cache_key", rotatedID) {
			changed = true
		}
	}
	return changed
}

// ApplyCodexSessionRotationHeaders rewrites outbound session headers to rotatedID while
// preserving existing header key casing.
func ApplyCodexSessionRotationHeaders(headers http.Header, origin CodexSessionRotationOrigin, rotatedID string) bool {
	if headers == nil || strings.TrimSpace(rotatedID) == "" {
		return false
	}
	rotatedID = strings.TrimSpace(rotatedID)
	changed := false
	wroteSessionHeader := false
	for key, values := range headers {
		lower := strings.ToLower(strings.TrimSpace(key))
		if _, ok := codexSessionRotationHeaderSet[lower]; ok {
			if len(values) != 1 || values[0] != rotatedID {
				changed = true
			}
			headers[key] = []string{rotatedID}
			wroteSessionHeader = true
			continue
		}
		if lower == "x-client-request-id" && len(values) > 0 {
			cur := strings.TrimSpace(values[0])
			if _, matched := origin.Values[cur]; matched && cur != rotatedID {
				headers[key] = []string{rotatedID}
				changed = true
			}
			continue
		}
		if lower == "x-codex-turn-metadata" && len(values) > 0 {
			rawMeta := strings.TrimSpace(values[0])
			if rawMeta == "" || !ojson.Valid(rawMeta) {
				continue
			}
			metaDoc := ojson.NewDocString(rawMeta)
			metaChanged := false
			for _, path := range codexSessionTurnMetadataPaths {
				res := metaDoc.Get(path)
				if res.Type != ojson.String || strings.TrimSpace(res.String()) == "" {
					continue
				}
				if SetStringIfDifferentDoc(metaDoc, path, rotatedID) {
					metaChanged = true
				}
			}
			if metaChanged {
				headers[key] = []string{metaDoc.String()}
				changed = true
			}
		}
	}
	if !wroteSessionHeader && !origin.HasSessionHeader {
		headers.Set("Session-Id", rotatedID)
		changed = true
	}
	return changed
}

// CodexSessionRotationFingerprint summarizes the outbound session identity carried on the wire
// so a retry aborts immediately if nothing actually changed.
func CodexSessionRotationFingerprint(headers http.Header, body []byte) string {
	var parts []string
	for key, values := range headers {
		lower := strings.ToLower(strings.TrimSpace(key))
		if _, ok := codexSessionRotationHeaderSet[lower]; ok || lower == "x-client-request-id" {
			parts = append(parts, "h:"+lower+"="+strings.Join(values, ","))
			continue
		}
		if lower == "x-codex-turn-metadata" && len(values) > 0 && ojson.Valid(values[0]) {
			for _, path := range codexSessionTurnMetadataPaths {
				if res := ojson.Get(values[0], path); res.Type == ojson.String && strings.TrimSpace(res.String()) != "" {
					parts = append(parts, "m:"+path+"="+strings.TrimSpace(res.String()))
				}
			}
		}
	}
	if len(body) > 0 {
		for _, path := range codexSessionRotationBodyPaths {
			if res := ojson.GetBytesNoCopy(body, path); res.Type == ojson.String && strings.TrimSpace(res.String()) != "" {
				parts = append(parts, "b:"+path+"="+strings.TrimSpace(res.String()))
			}
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, "\x00")
}

func headerValueIgnoreCase(headers http.Header, name string) string {
	for key, values := range headers {
		if !strings.EqualFold(key, name) {
			continue
		}
		for _, value := range values {
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

// CodexSessionRotationState tracks per-request rotation retries.
type CodexSessionRotationState struct {
	Rotator         *CodexSessionRotator
	Scope           string
	Origin          CodexSessionRotationOrigin
	PreFinalizeBody []byte
	ActiveID        string
	UsingRotation   bool
	MaxTurns        int
	LastFingerprint string

	retries         int
	freshRetrySpent bool
}

// NewCodexSessionRotationState acquires the current session slot (proactively rotating
// when maxTurns > 0 and the session reaches its request threshold) using rotator.
func NewCodexSessionRotationState(rotator *CodexSessionRotator, scope string, origin CodexSessionRotationOrigin, preFinalizeBody []byte, maxTurns int) *CodexSessionRotationState {
	if rotator == nil {
		rotator = GlobalCodexSessionRotator
	}
	if maxTurns < 0 {
		maxTurns = 0
	}
	activeID := origin.PrimaryValue
	usingRotation := false
	if mapped, ok := rotator.Acquire(scope, origin.Key, maxTurns); ok {
		activeID = mapped
		usingRotation = true
	}
	return &CodexSessionRotationState{
		Rotator:         rotator,
		Scope:           scope,
		Origin:          origin,
		PreFinalizeBody: preFinalizeBody,
		ActiveID:        activeID,
		UsingRotation:   usingRotation,
		MaxTurns:        maxTurns,
	}
}

// PrepareRetry checks whether statusCode/body represents a per-session turn/call limit
// and advances to the next rotated session UUID when retries remain.
func (s *CodexSessionRotationState) PrepareRetry(statusCode int, body []byte) (string, bool) {
	if s == nil || !IsCodexSessionTurnLimitError(statusCode, body) {
		return "", false
	}
	if s.retries >= codexSessionTurnLimitMaxRetry || s.freshRetrySpent {
		return "", false
	}
	nextID, fresh := s.Rotator.Rotate(s.Scope, s.Origin.Key, s.ActiveID, s.MaxTurns)
	if nextID == "" {
		return "", false
	}
	if fresh {
		s.freshRetrySpent = true
	}
	s.retries++
	s.ActiveID = nextID
	s.UsingRotation = true
	return nextID, true
}

// RecordSuccess records an upstream 2xx response against the active session ID
// when proactive rotation (MaxTurns > 0) is configured.
func (s *CodexSessionRotationState) RecordSuccess() {
	if s == nil || s.MaxTurns <= 0 || s.Scope == "" || s.Origin.Key == "" {
		return
	}
	usedID := ""
	if s.UsingRotation {
		usedID = s.ActiveID
	}
	s.Rotator.RecordSuccess(s.Scope, s.Origin.Key, usedID)
}

// PrepareRetryError checks an executor error carrying an HTTP status code and
// advances to the next rotated session UUID when retries remain.
func (s *CodexSessionRotationState) PrepareRetryError(err error) (string, bool) {
	if s == nil || err == nil {
		return "", false
	}
	var statusCarrier interface{ StatusCode() int }
	if !errors.As(err, &statusCarrier) {
		return "", false
	}
	return s.PrepareRetry(statusCarrier.StatusCode(), []byte(err.Error()))
}

// RecordFingerprint checks whether the rebuilt outbound request actually changed its
// session identity compared to the previous failed attempt.
func (s *CodexSessionRotationState) RecordFingerprint(fp string) bool {
	if s == nil {
		return true
	}
	if s.LastFingerprint != "" && fp == s.LastFingerprint {
		return false
	}
	s.LastFingerprint = fp
	return true
}

// IsCodexSessionTurnLimitStatusError checks an executor error carrying an HTTP status code.
func IsCodexSessionTurnLimitStatusError(err error) bool {
	if err == nil {
		return false
	}
	var statusCarrier interface{ StatusCode() int }
	if !errors.As(err, &statusCarrier) {
		return false
	}
	return IsCodexSessionTurnLimitError(statusCarrier.StatusCode(), []byte(err.Error()))
}

// IsCodexSessionTurnLimitError reports whether an HTTP 400 error body indicates that
// the upstream rejected the request because the current session reached a cumulative
// turn, reply, call, or request count limit.
func IsCodexSessionTurnLimitError(statusCode int, body []byte) bool {
	if statusCode != http.StatusBadRequest {
		return false
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return false
	}
	if !ojson.ValidBytes(trimmed) {
		if len(trimmed) > codexSessionTurnLimitMaxBytes || !utf8.Valid(trimmed) {
			return false
		}
		lower := strings.ToLower(string(trimmed))
		if strings.HasPrefix(lower, "<html") || strings.HasPrefix(lower, "<!doctype") {
			return false
		}
		return matchesCodexSessionTurnLimitMessage(string(trimmed))
	}

	root := ojson.GetBytesNoCopy(trimmed, "@this")
	for _, path := range []string{"error.code", "code", "body.error.code", "response.error.code"} {
		code := strings.ToLower(strings.TrimSpace(root.Get(path).String()))
		if code == "" {
			continue
		}
		if _, excluded := codexSessionLimitExcludedCodes[code]; excluded {
			return false
		}
		if _, explicit := codexSessionLimitExplicitCodes[code]; explicit {
			return true
		}
	}
	for _, path := range []string{"error.type", "type", "body.error.type", "response.error.type"} {
		errType := strings.ToLower(strings.TrimSpace(root.Get(path).String()))
		if _, excluded := codexSessionLimitExcludedTypes[errType]; excluded {
			return false
		}
	}
	for _, path := range []string{"error.param", "param", "body.error.param", "response.error.param"} {
		param := strings.ToLower(strings.TrimSpace(root.Get(path).String()))
		if _, excluded := codexSessionLimitExcludedParams[param]; excluded {
			return false
		}
	}

	candidates := make([]string, 0, 4)
	for _, path := range []string{"error.message", "message", "body.error.message", "response.error.message", "detail.message", "msg"} {
		if res := root.Get(path); res.Type == ojson.String {
			if msg := strings.TrimSpace(res.String()); msg != "" {
				candidates = append(candidates, msg)
			}
		}
	}
	for _, path := range []string{"detail", "error"} {
		if res := root.Get(path); res.Type == ojson.String {
			if msg := strings.TrimSpace(res.String()); msg != "" {
				candidates = append(candidates, msg)
			}
		}
	}
	for _, msg := range candidates {
		if matchesCodexSessionTurnLimitMessage(msg) {
			return true
		}
	}
	return false
}

func matchesCodexSessionTurnLimitMessage(raw string) bool {
	if utf8.RuneCountInString(raw) > codexSessionTurnLimitMaxRunes {
		return false
	}
	normalized := strings.ToLower(strings.TrimSpace(codexSessionLimitSpaceRe.ReplaceAllString(raw, " ")))
	if normalized == "" {
		return false
	}
	if codexSessionLimitNegRe.MatchString(normalized) {
		return false
	}
	if !codexSessionLimitScopeRe.MatchString(normalized) {
		return false
	}
	if !codexSessionLimitSignalRe.MatchString(normalized) {
		return false
	}
	return codexSessionLimitUnitRe.MatchString(normalized) || codexSessionLimitNewSessionRe.MatchString(normalized)
}

type codexSessionRotationIdentityKey struct{}

// WithCodexSessionRotationIdentity attaches an active rotated session ID for downstream
// WebSocket / relay request builders.
func WithCodexSessionRotationIdentity(ctx context.Context, sessionID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, codexSessionRotationIdentityKey{}, strings.TrimSpace(sessionID))
}

// CodexSessionRotationIdentityFromContext returns the active rotated session ID, if any.
func CodexSessionRotationIdentityFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(codexSessionRotationIdentityKey{}).(string)
	return strings.TrimSpace(id)
}
