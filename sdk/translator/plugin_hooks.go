package translator

import "context"

// PluginHooks defines optional translator extension hooks provided by plugins.
type PluginHooks interface {
	NormalizeRequest(ctx context.Context, from, to Format, model string, body []byte, stream bool) []byte
	TranslateRequest(ctx context.Context, from, to Format, model string, body []byte, stream bool) ([]byte, bool)
	NormalizeResponseBefore(ctx context.Context, from, to Format, model string, originalRequestRawJSON, requestRawJSON, body []byte, stream bool) []byte
	TranslateResponse(ctx context.Context, from, to Format, model string, originalRequestRawJSON, requestRawJSON, body []byte, stream bool) ([]byte, bool)
	NormalizeResponseAfter(ctx context.Context, from, to Format, model string, originalRequestRawJSON, requestRawJSON, body []byte, stream bool) []byte
}

// OptionalRequestPluginHooks may be implemented by PluginHooks instances to
// report whether any active plugin currently registers request normalization or
// translation capabilities, allowing zero-copy fast paths when inactive.
type OptionalRequestPluginHooks interface {
	HasActiveRequestNormalizer() bool
	HasActiveRequestTranslator() bool
}

// OptionalResponsePluginHooks may be implemented by PluginHooks instances to
// report whether any active plugin currently registers response normalization
// or translation capabilities, avoiding passthrough copies when inactive.
type OptionalResponsePluginHooks interface {
	HasActiveResponseBeforeNormalizer() bool
	HasActiveResponseTranslator() bool
	HasActiveResponseAfterNormalizer() bool
}

// ScopedResponsePluginHooks may be implemented by PluginHooks instances to
// report whether any active plugin currently handles response normalization
// or translation for a specific (from, to) format pair.
type ScopedResponsePluginHooks interface {
	HasActiveResponseBeforeNormalizerFor(from, to Format) bool
	HasActiveResponseTranslatorFor(from, to Format) bool
	HasActiveResponseAfterNormalizerFor(from, to Format) bool
}
