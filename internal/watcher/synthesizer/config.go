package synthesizer

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/constant"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/watcher/diff"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/credentials"
)

// ConfigSynthesizer generates Auth entries from configuration API keys.
// It handles Gemini, Interactions, Claude, Codex, xAI, OpenAI-compat, and Vertex-compat providers.
type ConfigSynthesizer struct{}

// NewConfigSynthesizer creates a new ConfigSynthesizer instance.
func NewConfigSynthesizer() *ConfigSynthesizer {
	return &ConfigSynthesizer{}
}

// DisabledModelProbeCredentials builds detached snapshots for management probes.
// The normal watcher never receives these credentials.
func DisabledModelProbeCredentials(cfg *config.Config) ([]*coreauth.Auth, map[string][]string, error) {
	models := make(map[string][]string)
	auths, err := NewConfigSynthesizer().Synthesize(&SynthesisContext{
		Config: cfg, Now: time.Now(), IDGenerator: NewStableIDGenerator(), disabledProbeModels: models,
	})
	return auths, models, err
}

func keepConfigCredential(ctx *SynthesisContext, disabled bool) bool {
	return disabled == (ctx.disabledProbeModels != nil)
}

func applyModelProbeSnapshot[T interface{ GetName() string }](ctx *SynthesisContext, auth *coreauth.Auth, entries []T) {
	if ctx.disabledProbeModels == nil {
		return
	}
	auth.Disabled = true
	auth.Status = coreauth.StatusDisabled
	auth.ID = "probe:" + auth.ID
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.GetName())
	}
	ctx.disabledProbeModels[auth.ID] = names
}

// authProxyConnectionPool converts a per-credential pool override from config into
// the SDK representation carried on the auth record. Values are copied so the auth
// snapshot never aliases a live config field.
func authProxyConnectionPool(pool *config.ProxyConnectionPoolConfig) *coreauth.ProxyConnectionPoolOverride {
	return credentials.ConnectionPoolOverride(pool)
}

// openAICompatConnectionPool resolves the pool override for one OpenAI-compatible
// key: the per-key block wins field by field, so a key that overrides only one value
// keeps inheriting the provider-group default for the rest.
// OpenAICompatConnectionPool resolves the effective connection-pool config for an OpenAI-compatible entry.
func OpenAICompatConnectionPool(compat *config.OpenAICompatibility, entry *config.OpenAICompatibilityAPIKey) *config.ProxyConnectionPoolConfig {
	return openAICompatConnectionPool(compat, entry)
}

func openAICompatConnectionPool(compat *config.OpenAICompatibility, entry *config.OpenAICompatibilityAPIKey) *config.ProxyConnectionPoolConfig {
	var group *config.ProxyConnectionPoolConfig
	if compat != nil {
		group = compat.ConnectionPool
	}
	if entry == nil || entry.ConnectionPool == nil {
		return group
	}
	merged := *entry.ConnectionPool
	if group != nil {
		if merged.Enabled == nil {
			merged.Enabled = group.Enabled
		}
		if strings.TrimSpace(merged.IdleConnTimeout) == "" {
			merged.IdleConnTimeout = group.IdleConnTimeout
		}
		if merged.MaxIdleConnsPerHost == nil {
			merged.MaxIdleConnsPerHost = group.MaxIdleConnsPerHost
		}
	}
	return &merged
}

func effectiveAPIKeyRequestCompression(raw string) string {
	if mode := config.NormalizeConfiguredRequestCompression(raw); mode != "" {
		return mode
	}
	return coreauth.RequestCompressionAuto
}

// ConfigCredential retains the exact source position even when an earlier
// entry was filtered. KeyIndex is -1 unless a nested compatibility key was used.
type ConfigCredential struct {
	Auth     *coreauth.Auth
	Family   string
	Index    int
	KeyIndex int
}

func addMaxConcurrencyToAttrs(limit *int, attrs map[string]string) {
	if limit == nil || *limit <= 0 {
		return
	}
	attrs[coreauth.AttributeMaxConcurrency] = strconv.Itoa(*limit)
}

func addProviderMaxConcurrencyToAttrs(limit *int, groupKey string, attrs map[string]string) {
	if limit == nil || *limit <= 0 || strings.TrimSpace(groupKey) == "" {
		return
	}
	attrs[coreauth.AttributeProviderConcurrencyKey] = groupKey
	attrs[coreauth.AttributeProviderMaxConcurrency] = strconv.Itoa(*limit)
}

func openAICompatConcurrencyKey(providerName, base, prefix string, occurrence int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d", providerName, base, prefix, occurrence)))
	return "openai-compat:" + hex.EncodeToString(sum[:12])
}

// Synthesize generates Auth entries from config API keys.
func (s *ConfigSynthesizer) Synthesize(ctx *SynthesisContext) ([]*coreauth.Auth, error) {
	rows, err := s.ConfigCredentials(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*coreauth.Auth, len(rows))
	for i := range rows {
		out[i] = rows[i].Auth
	}
	return out, nil
}

// ConfigCredentials returns the generated auths and their configuration origins.
func (s *ConfigSynthesizer) ConfigCredentials(ctx *SynthesisContext) ([]ConfigCredential, error) {
	out := make([]ConfigCredential, 0, 32)
	if ctx == nil || ctx.Config == nil {
		return out, nil
	}
	if ctx.IDGenerator == nil {
		local := *ctx
		local.IDGenerator = NewStableIDGenerator()
		ctx = &local
	}
	if errValidate := ctx.Config.ValidateCredentialWeights(); errValidate != nil {
		return nil, fmt.Errorf("synthesize config API key auths: %w", errValidate)
	}
	if errValidate := ctx.Config.ValidateMaxConcurrencies(); errValidate != nil {
		return nil, fmt.Errorf("synthesize config API key auths: %w", errValidate)
	}

	// Gemini API Keys
	out = append(out, s.synthesizeGeminiKeys(ctx)...)
	// Native Interactions API Keys
	out = append(out, s.synthesizeInteractionsKeys(ctx)...)
	// Claude API Keys
	out = append(out, s.synthesizeClaudeKeys(ctx)...)
	// Codex API Keys
	out = append(out, s.synthesizeCodexKeys(ctx)...)
	// xAI API Keys
	out = append(out, s.synthesizeXAIKeys(ctx)...)
	// Meta API Keys
	out = append(out, s.synthesizeMetaKeys(ctx)...)
	// OpenAI-compat
	out = append(out, s.synthesizeOpenAICompat(ctx)...)
	// Vertex-compat
	out = append(out, s.synthesizeVertexCompat(ctx)...)

	return out, nil
}

// synthesizeGeminiKeys creates Auth entries for Gemini API keys.
func (s *ConfigSynthesizer) synthesizeGeminiKeys(ctx *SynthesisContext) []ConfigCredential {
	return s.synthesizeGeminiKeyEntries(ctx, ctx.Config.GeminiKey, "gemini:apikey", "gemini", "gemini-apikey", constant.Gemini)
}

// synthesizeInteractionsKeys creates Auth entries for native Interactions API keys.
func (s *ConfigSynthesizer) synthesizeInteractionsKeys(ctx *SynthesisContext) []ConfigCredential {
	return s.synthesizeGeminiKeyEntries(ctx, ctx.Config.InteractionsKey, "gemini-interactions:apikey", "interactions", "interactions-apikey", constant.GeminiInteractions)
}

func (s *ConfigSynthesizer) synthesizeGeminiKeyEntries(ctx *SynthesisContext, entries []config.GeminiKey, idKind, sourceName, label, provider string) []ConfigCredential {
	now := ctx.Now
	idGen := ctx.IDGenerator

	out := make([]ConfigCredential, 0, len(entries))
	for i := range entries {
		entry := entries[i]
		key := strings.TrimSpace(entry.APIKey)
		base := strings.TrimSpace(entry.BaseURL)
		if key == "" && base == "" {
			continue
		}
		prefix := strings.TrimSpace(entry.Prefix)
		proxyURL := strings.TrimSpace(entry.ProxyURL)
		idParts := []string{key, base, proxyURL, prefix, config.FormatSortedHeaders(entry.Headers)}
		if poolID := config.FormatConnectionPoolDedupID(entry.ConnectionPool); poolID != "" {
			idParts = append(idParts, poolID)
		}
		id, token := idGen.Next(idKind, idParts...)
		if !keepConfigCredential(ctx, entry.Disabled || hasExcludedAllPattern(entry.ExcludedModels)) {
			continue
		}
		attrs := map[string]string{
			"source":       fmt.Sprintf("config:%s[%s]", sourceName, token),
			"config_index": strconv.Itoa(i),
		}
		if key != "" {
			attrs["api_key"] = key
		}
		metadata := map[string]any{}
		if entry.DisableCooling != nil {
			metadata["disable_cooling"] = *entry.DisableCooling
		}
		addRequestRetryToMetadata(entry.RequestRetry, metadata)
		addRequestScopedErrorsToMetadata(entry.RequestScopedErrors, metadata)
		if entry.Priority != 0 {
			attrs["priority"] = strconv.Itoa(entry.Priority)
		}
		credentials.ApplyAccountID(entry.AccountID, attrs)
		credentials.ApplyWeight(entry.Weight, attrs)
		addMaxConcurrencyToAttrs(entry.MaxConcurrency, attrs)
		if base != "" {
			attrs["base_url"] = base
		}
		entryLabel := label
		if providerName := strings.TrimSpace(entry.Name); providerName != "" {
			attrs["provider_name"] = providerName
			entryLabel = providerName
		}
		if serviceTier := config.NormalizeConfiguredServiceTier(entry.ServiceTier); serviceTier != "" {
			attrs["service_tier"] = serviceTier
		}
		attrs[coreauth.AttributeRequestCompression] = effectiveAPIKeyRequestCompression(entry.RequestCompression)
		credentials.ApplyGeminiOptions(entry, attrs)
		if hash := diff.ComputeGeminiModelsHash(entry.Models); hash != "" {
			attrs["models_hash"] = hash
		}
		addConfigHeadersToAttrs(entry.Headers, attrs)
		a := &coreauth.Auth{
			ID:         id,
			Provider:   provider,
			Label:      entryLabel,
			Prefix:     prefix,
			Status:     coreauth.StatusActive,
			ProxyURL:   proxyURL,
			Attributes: attrs,
			Metadata:   metadata,
			CreatedAt:  now,
			UpdatedAt:  now,

			ProxyConnectionPool: authProxyConnectionPool(entry.ConnectionPool),
		}
		ApplyAuthExcludedModelsMeta(a, entry.ExcludedModels, "apikey")
		applyModelProbeSnapshot(ctx, a, entry.Models)
		if len(a.Metadata) == 0 {
			a.Metadata = nil
		}
		out = append(out, ConfigCredential{Auth: a, Family: a.Provider, Index: i, KeyIndex: -1})
	}
	return out
}

// synthesizeClaudeKeys creates Auth entries for Claude API keys.
func (s *ConfigSynthesizer) synthesizeClaudeKeys(ctx *SynthesisContext) []ConfigCredential {
	cfg := ctx.Config
	now := ctx.Now
	idGen := ctx.IDGenerator

	out := make([]ConfigCredential, 0, len(cfg.ClaudeKey))
	for i := range cfg.ClaudeKey {
		ck := cfg.ClaudeKey[i]
		key := strings.TrimSpace(ck.APIKey)
		base := strings.TrimSpace(ck.BaseURL)
		if key == "" && base == "" {
			continue
		}
		prefix := strings.TrimSpace(ck.Prefix)
		proxyURL := strings.TrimSpace(ck.ProxyURL)
		idParts := []string{key, base, proxyURL, prefix, config.FormatSortedHeaders(ck.Headers)}
		if poolID := config.FormatConnectionPoolDedupID(ck.ConnectionPool); poolID != "" {
			idParts = append(idParts, poolID)
		}
		id, token := idGen.Next("claude:apikey", idParts...)
		if !keepConfigCredential(ctx, ck.Disabled || hasExcludedAllPattern(ck.ExcludedModels)) {
			continue
		}
		attrs := map[string]string{
			"source":       fmt.Sprintf("config:claude[%s]", token),
			"config_index": strconv.Itoa(i),
		}
		if key != "" {
			attrs["api_key"] = key
		}
		metadata := map[string]any{}
		if ck.DisableCooling != nil {
			metadata["disable_cooling"] = *ck.DisableCooling
		}
		addRequestRetryToMetadata(ck.RequestRetry, metadata)
		addRequestScopedErrorsToMetadata(ck.RequestScopedErrors, metadata)
		if ck.Priority != 0 {
			attrs["priority"] = strconv.Itoa(ck.Priority)
		}
		credentials.ApplyAccountID(ck.AccountID, attrs)
		credentials.ApplyWeight(ck.Weight, attrs)
		addMaxConcurrencyToAttrs(ck.MaxConcurrency, attrs)
		if base != "" {
			attrs["base_url"] = base
		}
		entryLabel := "claude-apikey"
		if providerName := strings.TrimSpace(ck.Name); providerName != "" {
			attrs["provider_name"] = providerName
			entryLabel = providerName
		}
		if serviceTier := config.NormalizeConfiguredServiceTier(ck.ServiceTier); serviceTier != "" {
			attrs["service_tier"] = serviceTier
		}
		// An explicit per-key mode wins; otherwise let the provider own gzip and its fallback.
		if ck.RequestCompression != "" || !cfg.Claude.UpstreamRequestCompression {
			attrs[coreauth.AttributeRequestCompression] = effectiveAPIKeyRequestCompression(ck.RequestCompression)
		}
		credentials.ApplyClaudeAttributes(ck, attrs)
		if hash := diff.ComputeClaudeModelsHash(ck.Models); hash != "" {
			attrs["models_hash"] = hash
		}
		addConfigHeadersToAttrs(ck.Headers, attrs)
		a := &coreauth.Auth{
			ID:         id,
			Provider:   "claude",
			Label:      entryLabel,
			Prefix:     prefix,
			Status:     coreauth.StatusActive,
			ProxyURL:   proxyURL,
			Attributes: attrs,
			Metadata:   metadata,
			CreatedAt:  now,
			UpdatedAt:  now,

			ProxyConnectionPool: authProxyConnectionPool(ck.ConnectionPool),
		}
		ApplyAuthExcludedModelsMeta(a, ck.ExcludedModels, "apikey")
		applyModelProbeSnapshot(ctx, a, ck.Models)
		if len(a.Metadata) == 0 {
			a.Metadata = nil
		}
		out = append(out, ConfigCredential{Auth: a, Family: a.Provider, Index: i, KeyIndex: -1})
	}
	return out
}

// synthesizeCodexKeys creates Auth entries for Codex API keys.
func (s *ConfigSynthesizer) synthesizeCodexKeys(ctx *SynthesisContext) []ConfigCredential {
	return s.synthesizeCodexStyleKeys(ctx, ctx.Config.CodexKey, "codex")
}

// synthesizeXAIKeys creates Auth entries for xAI API keys.
func (s *ConfigSynthesizer) synthesizeXAIKeys(ctx *SynthesisContext) []ConfigCredential {
	return s.synthesizeCodexStyleKeys(ctx, ctx.Config.XAIKey, "xai")
}

// synthesizeMetaKeys creates Auth entries for Meta API keys.
func (s *ConfigSynthesizer) synthesizeMetaKeys(ctx *SynthesisContext) []ConfigCredential {
	return s.synthesizeCodexStyleKeys(ctx, ctx.Config.MetaKey, "meta")
}

func (s *ConfigSynthesizer) synthesizeCodexStyleKeys(ctx *SynthesisContext, entries []config.CodexKey, provider string) []ConfigCredential {
	now := ctx.Now
	idGen := ctx.IDGenerator

	out := make([]ConfigCredential, 0, len(entries))
	for i := range entries {
		entry := entries[i]
		key := strings.TrimSpace(entry.APIKey)
		baseURL := strings.TrimSpace(entry.BaseURL)
		if key == "" && baseURL == "" {
			continue
		}
		prefix := strings.TrimSpace(entry.Prefix)
		proxyURL := strings.TrimSpace(entry.ProxyURL)
		idParts := []string{key, baseURL, proxyURL, prefix, config.FormatSortedHeaders(entry.Headers)}
		if poolID := config.FormatConnectionPoolDedupID(entry.ConnectionPool); poolID != "" {
			idParts = append(idParts, poolID)
		}
		id, token := idGen.Next(provider+":apikey", idParts...)
		if !keepConfigCredential(ctx, entry.Disabled || hasExcludedAllPattern(entry.ExcludedModels)) {
			continue
		}
		attrs := map[string]string{
			"source":       fmt.Sprintf("config:%s[%s]", provider, token),
			"config_index": strconv.Itoa(i),
		}
		if key != "" {
			attrs["api_key"] = key
		}
		metadata := map[string]any{}
		if entry.DisableCooling != nil {
			metadata["disable_cooling"] = *entry.DisableCooling
		}
		addRequestRetryToMetadata(entry.RequestRetry, metadata)
		addRequestScopedErrorsToMetadata(entry.RequestScopedErrors, metadata)
		if entry.Priority != 0 {
			attrs["priority"] = strconv.Itoa(entry.Priority)
		}
		credentials.ApplyAccountID(entry.AccountID, attrs)
		credentials.ApplyWeight(entry.Weight, attrs)
		addMaxConcurrencyToAttrs(entry.MaxConcurrency, attrs)
		if baseURL != "" {
			attrs["base_url"] = baseURL
		}
		entryLabel := provider + "-apikey"
		if providerName := strings.TrimSpace(entry.Name); providerName != "" {
			attrs["provider_name"] = providerName
			entryLabel = providerName
		}
		if serviceTier := config.NormalizeConfiguredServiceTier(entry.ServiceTier); serviceTier != "" {
			attrs["service_tier"] = serviceTier
		}
		attrs[coreauth.AttributeRequestCompression] = effectiveAPIKeyRequestCompression(entry.RequestCompression)
		credentials.ApplyCodexOptions(provider, entry, attrs)
		if provider == "codex" && entry.WebsocketRelay {
			attrs["websocket_relay"] = "true"
		}
		if provider == "codex" && entry.RotateSessionOnTurnLimit {
			attrs[coreauth.AttributeCodexRotateSessionOnTurnLimit] = "true"
			if entry.RotateSessionMaxTurns > 0 {
				attrs[coreauth.AttributeCodexRotateSessionMaxTurns] = strconv.Itoa(entry.RotateSessionMaxTurns)
			}
		}
		if hash := diff.ComputeCodexModelsHash(entry.Models); hash != "" {
			attrs["models_hash"] = hash
		}
		addConfigHeadersToAttrs(entry.Headers, attrs)
		a := &coreauth.Auth{
			ID:                  id,
			Provider:            provider,
			Label:               entryLabel,
			Prefix:              prefix,
			Status:              coreauth.StatusActive,
			ProxyURL:            strings.TrimSpace(entry.ProxyURL),
			Attributes:          attrs,
			Metadata:            metadata,
			CreatedAt:           now,
			UpdatedAt:           now,
			ProxyConnectionPool: authProxyConnectionPool(entry.ConnectionPool),
		}
		ApplyAuthExcludedModelsMeta(a, entry.ExcludedModels, "apikey")
		applyModelProbeSnapshot(ctx, a, entry.Models)
		if len(a.Metadata) == 0 {
			a.Metadata = nil
		}
		out = append(out, ConfigCredential{Auth: a, Family: a.Provider, Index: i, KeyIndex: -1})
	}
	return out
}

// synthesizeOpenAICompat creates Auth entries for OpenAI-compatible providers.
func (s *ConfigSynthesizer) synthesizeOpenAICompat(ctx *SynthesisContext) []ConfigCredential {
	cfg := ctx.Config
	now := ctx.Now
	idGen := ctx.IDGenerator

	out := make([]ConfigCredential, 0)
	compatOccurrences := make(map[string]int, len(cfg.OpenAICompatibility))
	for i := range cfg.OpenAICompatibility {
		compat := &cfg.OpenAICompatibility[i]
		prefix := strings.TrimSpace(compat.Prefix)
		providerName := strings.ToLower(strings.TrimSpace(compat.Name))
		if providerName == "" {
			providerName = "openai-compatibility"
		}
		internalProviderKey := util.OpenAICompatibleProviderKey(providerName)
		base := strings.TrimSpace(compat.BaseURL)
		identitySig := providerName + "\x00" + base + "\x00" + prefix
		occurrence := compatOccurrences[identitySig]
		compatOccurrences[identitySig] = occurrence + 1
		if !keepConfigCredential(ctx, compat.Disabled) {
			continue
		}
		providerConcurrencyKey := openAICompatConcurrencyKey(providerName, base, prefix, occurrence)
		disableCooling := compat.DisableCooling

		// Handle new APIKeyEntries format (preferred)
		createdEntries := 0
		for j := range compat.APIKeyEntries {
			entry := &compat.APIKeyEntries[j]
			key := strings.TrimSpace(entry.APIKey)
			proxyURL := strings.TrimSpace(entry.ProxyURL)
			effectivePool := openAICompatConnectionPool(compat, entry)
			idKind := fmt.Sprintf("openai-compatibility:%s", providerName)
			idParts := []string{key, base, proxyURL}
			if poolID := config.FormatConnectionPoolDedupID(effectivePool); poolID != "" {
				idParts = append(idParts, poolID)
			}
			id, token := idGen.Next(idKind, idParts...)
			attrs := map[string]string{
				"source":       fmt.Sprintf("config:%s[%s]", providerName, token),
				"base_url":     base,
				"compat_name":  compat.Name,
				"provider_key": internalProviderKey,
				"config_index": strconv.Itoa(i),
			}
			metadata := map[string]any{}
			if disableCooling != nil {
				metadata["disable_cooling"] = *disableCooling
			}
			addRequestRetryToMetadata(compat.RequestRetry, metadata)
			addRequestScopedErrorsToMetadata(compat.RequestScopedErrors, metadata)
			if compat.Priority != 0 {
				attrs["priority"] = strconv.Itoa(compat.Priority)
			}
			accountID := strings.TrimSpace(entry.AccountID)
			if accountID == "" {
				accountID = strings.TrimSpace(compat.AccountID)
			}
			credentials.ApplyAccountID(accountID, attrs)
			credentials.ApplyWeight(entry.Weight, attrs)
			if serviceTier := config.NormalizeConfiguredServiceTier(compat.ServiceTier); serviceTier != "" {
				attrs["service_tier"] = serviceTier
			}
			attrs[coreauth.AttributeRequestCompression] = effectiveAPIKeyRequestCompression(compat.RequestCompression)
			credentials.ApplyFilePurposeOption(compat.ForceFilePurposeUserData, attrs)
			addMaxConcurrencyToAttrs(entry.MaxConcurrency, attrs)
			addProviderMaxConcurrencyToAttrs(compat.MaxConcurrency, providerConcurrencyKey, attrs)
			if key != "" {
				attrs["api_key"] = key
			}
			if hash := diff.ComputeOpenAICompatModelsHash(compat.Models); hash != "" {
				attrs["models_hash"] = hash
			}
			addConfigHeadersToAttrs(compat.Headers, attrs)
			a := &coreauth.Auth{
				ID:                  id,
				Provider:            internalProviderKey,
				Label:               compat.Name,
				Prefix:              prefix,
				Status:              coreauth.StatusActive,
				ProxyURL:            proxyURL,
				Attributes:          attrs,
				Metadata:            metadata,
				CreatedAt:           now,
				UpdatedAt:           now,
				ProxyConnectionPool: authProxyConnectionPool(openAICompatConnectionPool(compat, entry)),
			}
			applyModelProbeSnapshot(ctx, a, compat.Models)
			if len(a.Metadata) == 0 {
				a.Metadata = nil
			}
			out = append(out, ConfigCredential{Auth: a, Family: "openai-compatibility", Index: i, KeyIndex: j})
			createdEntries++
		}
		// Fallback: create entry without API key if no APIKeyEntries
		if createdEntries == 0 {
			effectivePool := openAICompatConnectionPool(compat, nil)
			idKind := fmt.Sprintf("openai-compatibility:%s", providerName)
			idParts := []string{base}
			if poolID := config.FormatConnectionPoolDedupID(effectivePool); poolID != "" {
				idParts = append(idParts, poolID)
			}
			id, token := idGen.Next(idKind, idParts...)
			attrs := map[string]string{
				"source":       fmt.Sprintf("config:%s[%s]", providerName, token),
				"base_url":     base,
				"compat_name":  compat.Name,
				"provider_key": internalProviderKey,
				"config_index": strconv.Itoa(i),
			}
			metadata := map[string]any{}
			if disableCooling != nil {
				metadata["disable_cooling"] = *disableCooling
			}
			addRequestRetryToMetadata(compat.RequestRetry, metadata)
			addRequestScopedErrorsToMetadata(compat.RequestScopedErrors, metadata)
			if compat.Priority != 0 {
				attrs["priority"] = strconv.Itoa(compat.Priority)
			}
			if serviceTier := config.NormalizeConfiguredServiceTier(compat.ServiceTier); serviceTier != "" {
				attrs["service_tier"] = serviceTier
			}
			attrs[coreauth.AttributeRequestCompression] = effectiveAPIKeyRequestCompression(compat.RequestCompression)
			credentials.ApplyFilePurposeOption(compat.ForceFilePurposeUserData, attrs)
			addProviderMaxConcurrencyToAttrs(compat.MaxConcurrency, providerConcurrencyKey, attrs)
			credentials.ApplyAccountID(compat.AccountID, attrs)
			if hash := diff.ComputeOpenAICompatModelsHash(compat.Models); hash != "" {
				attrs["models_hash"] = hash
			}
			addConfigHeadersToAttrs(compat.Headers, attrs)
			a := &coreauth.Auth{
				ID:                  id,
				Provider:            internalProviderKey,
				Label:               compat.Name,
				Prefix:              prefix,
				Status:              coreauth.StatusActive,
				Attributes:          attrs,
				Metadata:            metadata,
				CreatedAt:           now,
				UpdatedAt:           now,
				ProxyConnectionPool: authProxyConnectionPool(openAICompatConnectionPool(compat, nil)),
			}
			applyModelProbeSnapshot(ctx, a, compat.Models)
			if len(a.Metadata) == 0 {
				a.Metadata = nil
			}
			out = append(out, ConfigCredential{Auth: a, Family: "openai-compatibility", Index: i, KeyIndex: -1})
		}
	}
	return out
}

// synthesizeVertexCompat creates Auth entries for Vertex-compatible providers.
func (s *ConfigSynthesizer) synthesizeVertexCompat(ctx *SynthesisContext) []ConfigCredential {
	cfg := ctx.Config
	now := ctx.Now
	idGen := ctx.IDGenerator

	out := make([]ConfigCredential, 0, len(cfg.VertexCompatAPIKey))
	for i := range cfg.VertexCompatAPIKey {
		compat := &cfg.VertexCompatAPIKey[i]
		providerName := "vertex"
		base := strings.TrimSpace(compat.BaseURL)

		key := strings.TrimSpace(compat.APIKey)
		prefix := strings.TrimSpace(compat.Prefix)
		proxyURL := strings.TrimSpace(compat.ProxyURL)
		idKind := "vertex:apikey"
		idParts := []string{key, base, proxyURL}
		if poolID := config.FormatConnectionPoolDedupID(compat.ConnectionPool); poolID != "" {
			idParts = append(idParts, poolID)
		}
		id, token := idGen.Next(idKind, idParts...)
		if !keepConfigCredential(ctx, compat.Disabled || hasExcludedAllPattern(compat.ExcludedModels)) {
			continue
		}
		attrs := map[string]string{
			"source":       fmt.Sprintf("config:vertex-apikey[%s]", token),
			"base_url":     base,
			"provider_key": providerName,
			"config_index": strconv.Itoa(i),
		}
		if compat.Priority != 0 {
			attrs["priority"] = strconv.Itoa(compat.Priority)
		}
		credentials.ApplyAccountID(compat.AccountID, attrs)
		credentials.ApplyWeight(compat.Weight, attrs)
		addMaxConcurrencyToAttrs(compat.MaxConcurrency, attrs)
		if key != "" {
			attrs["api_key"] = key
		}
		if hash := diff.ComputeVertexCompatModelsHash(compat.Models); hash != "" {
			attrs["models_hash"] = hash
		}
		credentials.ApplyVertexAttributes(*compat, attrs)
		addConfigHeadersToAttrs(compat.Headers, attrs)
		metadata := map[string]any{}
		if compat.DisableCooling != nil {
			metadata["disable_cooling"] = *compat.DisableCooling
		}
		addRequestRetryToMetadata(compat.RequestRetry, metadata)
		entryLabel := "vertex-apikey"
		if customName := strings.TrimSpace(compat.Name); customName != "" {
			attrs["provider_name"] = customName
			entryLabel = customName
		}
		if serviceTier := config.NormalizeConfiguredServiceTier(compat.ServiceTier); serviceTier != "" {
			attrs["service_tier"] = serviceTier
		}
		attrs[coreauth.AttributeRequestCompression] = effectiveAPIKeyRequestCompression(compat.RequestCompression)
		addRequestScopedErrorsToMetadata(compat.RequestScopedErrors, metadata)
		a := &coreauth.Auth{
			ID:         id,
			Provider:   providerName,
			Label:      entryLabel,
			Prefix:     prefix,
			Status:     coreauth.StatusActive,
			ProxyURL:   proxyURL,
			Attributes: attrs,
			Metadata:   metadata,
			CreatedAt:  now,
			UpdatedAt:  now,

			ProxyConnectionPool: authProxyConnectionPool(compat.ConnectionPool),
		}
		ApplyAuthExcludedModelsMeta(a, compat.ExcludedModels, "apikey")
		applyModelProbeSnapshot(ctx, a, compat.Models)
		if len(a.Metadata) == 0 {
			a.Metadata = nil
		}
		out = append(out, ConfigCredential{Auth: a, Family: a.Provider, Index: i, KeyIndex: -1})
	}
	return out
}

func hasExcludedAllPattern(models []string) bool {
	for _, m := range models {
		if strings.TrimSpace(m) == "*" {
			return true
		}
	}
	return false
}
