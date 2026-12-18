package auth

import (
	"strings"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
)

// CloneModelInfoForCatalogRoute creates a shallow copy of model with deep-copied
// NativeCapabilities so route-level mutations never alias shared catalog metadata.
func CloneModelInfoForCatalogRoute(model *registry.ModelInfo) registry.ModelInfo {
	clone := *model
	if model.NativeCapabilities != nil {
		capabilities := *model.NativeCapabilities
		if model.NativeCapabilities.WebSearch != nil {
			webSearch := *model.NativeCapabilities.WebSearch
			capabilities.WebSearch = &webSearch
		}
		clone.NativeCapabilities = &capabilities
	}
	return clone
}

// ApplyExcludedModels filters models against case-insensitive wildcard exclusion patterns.
func ApplyExcludedModels(models []*registry.ModelInfo, excluded []string) []*registry.ModelInfo {
	if len(models) == 0 || len(excluded) == 0 {
		return models
	}

	patterns := make([]string, 0, len(excluded))
	for _, item := range excluded {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			patterns = append(patterns, strings.ToLower(trimmed))
		}
	}
	if len(patterns) == 0 {
		return models
	}

	filtered := make([]*registry.ModelInfo, 0, len(models))
	for _, model := range models {
		if model == nil {
			continue
		}
		modelID := strings.ToLower(strings.TrimSpace(model.ID))
		blocked := false
		for _, pattern := range patterns {
			if matchModelWildcard(pattern, modelID) {
				blocked = true
				break
			}
		}
		if !blocked {
			filtered = append(filtered, model)
		}
	}
	return filtered
}

func matchModelWildcard(pattern, value string) bool {
	if pattern == "" {
		return false
	}
	if !strings.Contains(pattern, "*") {
		return pattern == value
	}
	parts := strings.Split(pattern, "*")
	if prefix := parts[0]; prefix != "" {
		if !strings.HasPrefix(value, prefix) {
			return false
		}
		value = value[len(prefix):]
	}
	if suffix := parts[len(parts)-1]; suffix != "" {
		if !strings.HasSuffix(value, suffix) {
			return false
		}
		value = value[:len(value)-len(suffix)]
	}
	for i := 1; i < len(parts)-1; i++ {
		segment := parts[i]
		if segment == "" {
			continue
		}
		idx := strings.Index(value, segment)
		if idx < 0 {
			return false
		}
		value = value[idx+len(segment):]
	}
	return true
}

// RewriteModelInfoName rewrites a Gemini-style resource name (e.g. "models/<id>")
// when a model ID is renamed or prefixed.
func RewriteModelInfoName(name, oldID, newID string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return name
	}
	oldID = strings.TrimSpace(oldID)
	newID = strings.TrimSpace(newID)
	if oldID == "" || newID == "" || oldID == newID {
		return name
	}
	if strings.EqualFold(trimmed, oldID) {
		return newID
	}
	if strings.HasSuffix(trimmed, "/"+oldID) {
		prefix := strings.TrimSuffix(trimmed, oldID)
		return prefix + newID
	}
	if trimmed == "models/"+oldID {
		return "models/" + newID
	}
	return name
}

// ApplyModelPrefixes adds prefix-qualified routes for each model.
func ApplyModelPrefixes(models []*registry.ModelInfo, prefix string, forceModelPrefix bool) []*registry.ModelInfo {
	trimmedPrefix := strings.TrimSpace(prefix)
	if trimmedPrefix == "" || len(models) == 0 {
		return models
	}

	out := make([]*registry.ModelInfo, 0, len(models)*2)
	seen := make(map[string]struct{}, len(models)*2)

	addModel := func(model *registry.ModelInfo) {
		if model == nil {
			return
		}
		id := strings.TrimSpace(model.ID)
		if id == "" {
			return
		}
		if _, exists := seen[id]; exists {
			return
		}
		seen[id] = struct{}{}
		out = append(out, model)
	}

	for _, model := range models {
		if model == nil {
			continue
		}
		baseID := strings.TrimSpace(model.ID)
		if baseID == "" {
			continue
		}
		if !forceModelPrefix || trimmedPrefix == baseID {
			addModel(model)
		}
		clone := CloneModelInfoForCatalogRoute(model)
		clone.ID = trimmedPrefix + "/" + baseID
		if clone.MetadataModelID == "" {
			clone.MetadataModelID = baseID
		}
		if clone.Name != "" {
			clone.Name = RewriteModelInfoName(clone.Name, baseID, clone.ID)
		}
		clone.ExplicitInputModalities = model.ExplicitInputModalities
		addModel(&clone)
	}
	return out
}

// EffectiveOAuthModelAliases merges per-auth aliases (taking priority) with global
// channel aliases from cfg.OAuthModelAlias.
func EffectiveOAuthModelAliases(cfg *internalconfig.Config, channel string, attributes map[string]string) []internalconfig.OAuthModelAlias {
	perAuthAliases := OAuthModelAliasesFromAttributes(attributes)
	if cfg == nil || len(cfg.OAuthModelAlias) == 0 {
		return perAuthAliases
	}
	globalAliases := cfg.OAuthModelAlias[channel]
	if len(perAuthAliases) == 0 {
		return globalAliases
	}
	if len(globalAliases) == 0 {
		return perAuthAliases
	}
	out := make([]internalconfig.OAuthModelAlias, 0, len(perAuthAliases)+len(globalAliases))
	seenAlias := make(map[string]struct{}, len(perAuthAliases)+len(globalAliases))
	add := func(aliases []internalconfig.OAuthModelAlias) {
		for _, entry := range aliases {
			alias := strings.TrimSpace(entry.Alias)
			if alias == "" {
				continue
			}
			key := strings.ToLower(alias)
			if _, exists := seenAlias[key]; exists {
				continue
			}
			seenAlias[key] = struct{}{}
			out = append(out, entry)
		}
	}
	add(perAuthAliases)
	add(globalAliases)
	return out
}

// ApplyOAuthModelAliasEntries renames or forks model entries according to alias rules.
func ApplyOAuthModelAliasEntries(aliases []internalconfig.OAuthModelAlias, models []*registry.ModelInfo) []*registry.ModelInfo {
	type aliasEntry struct {
		alias       string
		displayName string
		fork        bool
	}

	forward := make(map[string][]aliasEntry, len(aliases))
	for i := range aliases {
		name := strings.TrimSpace(aliases[i].Name)
		alias := strings.TrimSpace(aliases[i].Alias)
		if name == "" || alias == "" || name == alias {
			continue
		}
		key := strings.ToLower(name)
		forward[key] = append(forward[key], aliasEntry{
			alias:       alias,
			displayName: strings.TrimSpace(aliases[i].DisplayName),
			fork:        aliases[i].Fork,
		})
	}
	if len(forward) == 0 {
		return models
	}

	out := make([]*registry.ModelInfo, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, model := range models {
		if model == nil {
			continue
		}
		id := strings.TrimSpace(model.ID)
		if id == "" {
			continue
		}
		key := strings.ToLower(id)
		entries := forward[key]
		if len(entries) == 0 {
			if _, exists := seen[id]; exists {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, model)
			continue
		}

		keepOriginal := false
		for _, entry := range entries {
			if entry.fork {
				keepOriginal = true
				break
			}
		}
		if keepOriginal {
			if _, exists := seen[id]; !exists {
				seen[id] = struct{}{}
				out = append(out, model)
			}
		}

		addedAlias := false
		for _, entry := range entries {
			mappedID := strings.TrimSpace(entry.alias)
			if mappedID == "" || mappedID == id {
				continue
			}
			if _, exists := seen[mappedID]; exists {
				continue
			}
			seen[mappedID] = struct{}{}
			clone := CloneModelInfoForCatalogRoute(model)
			clone.ID = mappedID
			if model.MetadataModelID != "" {
				clone.MetadataModelID = model.MetadataModelID
			} else {
				clone.MetadataModelID = id
			}
			clone.ExplicitInputModalities = model.ExplicitInputModalities
			if entry.displayName != "" {
				clone.DisplayName = entry.displayName
			}
			if clone.Name != "" {
				clone.Name = RewriteModelInfoName(clone.Name, id, mappedID)
			}
			out = append(out, &clone)
			addedAlias = true
		}

		if !keepOriginal && !addedAlias {
			if _, exists := seen[id]; exists {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, model)
		}
	}
	return out
}

// ApplyOAuthSettingEntries applies per-channel OAuth model settings (such as max-context-length).
func ApplyOAuthSettingEntries(settings []internalconfig.OAuthModelSetting, models []*registry.ModelInfo) []*registry.ModelInfo {
	if len(settings) == 0 || len(models) == 0 {
		return models
	}
	out := make([]*registry.ModelInfo, 0, len(models))
	for _, model := range models {
		if model == nil {
			continue
		}
		setting := internalconfig.ResolveOAuthModelSetting(settings, model.ID, model.MetadataModelID, model.Name)
		if setting != nil && setting.MaxContextLength > 0 {
			clone := *model
			clone.ContextLength = setting.MaxContextLength
			clone.MaxContextLength = setting.MaxContextLength
			out = append(out, &clone)
		} else {
			out = append(out, model)
		}
	}
	return out
}

// ApplyOAuthCredentialModelPipeline applies the standard OAuth credential model
// pipeline (custom models -> excluded models -> aliases -> OAuth settings -> prefix)
// to a base model catalog.
func ApplyOAuthCredentialModelPipeline(cfg *internalconfig.Config, auth *Auth, baseModels []*registry.ModelInfo) []*registry.ModelInfo {
	if auth == nil {
		return baseModels
	}
	provider := strings.ToLower(strings.TrimSpace(auth.Provider))
	authKind := auth.AuthKind()
	models := baseModels

	if !strings.EqualFold(strings.TrimSpace(authKind), AuthKindAPIKey) {
		var extraVertexNames []string
		if provider == "vertex" {
			aliases := EffectiveOAuthModelAliases(cfg, "vertex", auth.Attributes)
			for _, aliasEntry := range aliases {
				if name := strings.TrimSpace(aliasEntry.Name); name != "" {
					extraVertexNames = append(extraVertexNames, name)
				}
			}
		}
		models = AppendOAuthCustomModels(provider, authKind, auth, models, extraVertexNames)

		var excluded []string
		if cfg != nil && len(cfg.OAuthExcludedModels) > 0 {
			excluded = cfg.OAuthExcludedModels[provider]
		}
		if auth.Attributes != nil {
			if val, ok := auth.Attributes["excluded_models"]; ok && strings.TrimSpace(val) != "" {
				excluded = strings.Split(val, ",")
			}
		}
		models = ApplyExcludedModels(models, excluded)

		if channel := OAuthModelAliasChannel(provider, authKind); channel != "" {
			if aliases := EffectiveOAuthModelAliases(cfg, channel, auth.Attributes); len(aliases) > 0 {
				models = ApplyOAuthModelAliasEntries(aliases, models)
			}
			if cfg != nil && len(cfg.OAuthSettings) > 0 {
				if settings := cfg.OAuthSettings[channel]; len(settings) > 0 {
					models = ApplyOAuthSettingEntries(settings, models)
				}
			}
		}
	}

	return ApplyModelPrefixes(models, auth.Prefix, cfg != nil && cfg.ForceModelPrefix)
}
