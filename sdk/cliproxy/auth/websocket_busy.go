package auth

import (
	"errors"
	"net/http"
	"time"
)

const websocketBusyBody = `{"error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"Upstream account is busy. Please retry later."}}`

// WebsocketAccountBusyError is a temporary admission refusal, not quota exhaustion.
// It deliberately does not wrap the raw close frame, which can contain account data.
type WebsocketAccountBusyError struct {
	delay time.Duration
}

// NewWebsocketAccountBusyError backs off consecutive refusals on the selected
// credential and model. A success or a quiet minute resets the delay.
func NewWebsocketAccountBusyError(auth *Auth, model string, now time.Time) *WebsocketAccountBusyError {
	const initial = 5 * time.Second
	delay := initial
	state := existingModelState(auth, model)
	if state != nil && isTransientRateLimitResultError(state.LastError) && state.LastError.Message == websocketBusyBody &&
		!state.Quota.Exceeded && now.Sub(state.UpdatedAt) < time.Minute {
		previous := state.NextRetryAfter.Sub(state.UpdatedAt)
		delay = min(30*time.Second, max(initial, 2*previous))
	}
	return &WebsocketAccountBusyError{delay: delay}
}

func (*WebsocketAccountBusyError) Error() string                { return websocketBusyBody }
func (*WebsocketAccountBusyError) StatusCode() int              { return http.StatusTooManyRequests }
func (*WebsocketAccountBusyError) IsTransientRateLimit() bool   { return true }
func (e *WebsocketAccountBusyError) RetryAfter() *time.Duration { return &e.delay }
func (e *WebsocketAccountBusyError) SafeResponseHeaders() http.Header {
	return safeRetryAfterHeader(e.delay)
}

// IsWebsocketAccountBusy distinguishes an explicit busy close from other 429s.
func IsWebsocketAccountBusy(err error) bool {
	var busy *WebsocketAccountBusyError
	return errors.As(err, &busy)
}
