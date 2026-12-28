package auth

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/MoeForge/moego/json"
	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/modelconfig"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
)

const (
	// AttributeCustomModels stores JSON-encoded per-credential custom models on auth.Attributes.
	AttributeCustomModels = "custom_models"
	// AttributeVertexModelOpenAPI stores JSON-encoded per-model Vertex OpenAPI overrides.
	AttributeVertexModelOpenAPI = "vertex_model_openapi"
)

// CredentialModel defines a user-configured custom model entry on an OAuth/file-backed credential.
// When Alias is empty or identical to Name, the model is exposed directly under Name.
// When Alias differs from Name, it also defines a per-credential model alias.
type CredentialModel struct {
	Name         string `json:"name"`
	Alias        string `json:"alias,omitempty"`
	DisplayName  string `json:"display-name,omitempty"`
	Fork         bool   `json:"fork,omitempty"`
	ForceMapping bool   `json:"force-mapping,omitempty"`
	OpenAPI      *bool  `json:"openapi,omitempty"`
}

// SanitizeCredentialModels trims, normalizes, and deduplicates credential custom model entries.
func SanitizeCredentialModels(models []CredentialModel) []CredentialModel {
	if len(models) == 0 {
		return nil
	}
	out := make([]CredentialModel, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, entry := range models {
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			continue
		}
		alias := strings.TrimSpace(entry.Alias)
		displayName := strings.TrimSpace(entry.DisplayName)
		fork := entry.Fork
		forceMapping := entry.ForceMapping
		if alias == name {
			alias = ""
		}
		if alias == "" {
			fork = false
			forceMapping = false
		}
		var dedupKey string
		if alias != "" {
			dedupKey = "a:" + strings.ToLower(alias)
		} else {
			dedupKey = "n:" + strings.ToLower(name)
		}
		if _, exists := seen[dedupKey]; exists {
			continue
		}
		seen[dedupKey] = struct{}{}

		var openAPI *bool
		if entry.OpenAPI != nil {
			v := *entry.OpenAPI
			openAPI = &v
		}
		out = append(out, CredentialModel{
			Name:         name,
			Alias:        alias,
			DisplayName:  displayName,
			Fork:         fork,
			ForceMapping: forceMapping,
			OpenAPI:      openAPI,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ParseCredentialModelsRaw strictly parses and validates a "models" patch or upload value.
// Accepted inputs are nil, []string, []CredentialModel, or []any containing strings or objects.
func ParseCredentialModelsRaw(raw any) ([]CredentialModel, error) {
	if raw == nil {
		return nil, nil
	}
	switch typed := raw.(type) {
	case []CredentialModel:
		return SanitizeCredentialModels(typed), nil
	case []string:
		parsed := make([]CredentialModel, 0, len(typed))
		for _, item := range typed {
			if name := strings.TrimSpace(item); name != "" {
				parsed = append(parsed, CredentialModel{Name: name})
			}
		}
		return SanitizeCredentialModels(parsed), nil
	case []any:
		parsed := make([]CredentialModel, 0, len(typed))
		for idx, item := range typed {
			entry, ok, errEntry := parseCredentialModelElementStrict(item, idx)
			if errEntry != nil {
				return nil, errEntry
			}
			if ok {
				parsed = append(parsed, entry)
			}
		}
		return SanitizeCredentialModels(parsed), nil
	default:
		return nil, fmt.Errorf("models must be an array or null")
	}
}

func parseCredentialModelElementStrict(item any, idx int) (CredentialModel, bool, error) {
	switch elem := item.(type) {
	case string:
		name := strings.TrimSpace(elem)
		if name == "" {
			return CredentialModel{}, false, nil
		}
		return CredentialModel{Name: name}, true, nil
	case map[string]any:
		rawName, hasName := elem["name"]
		if !hasName || rawName == nil {
			return CredentialModel{}, false, fmt.Errorf("models[%d].name must be a non-empty string", idx)
		}
		nameStr, okName := rawName.(string)
		if !okName || strings.TrimSpace(nameStr) == "" {
			return CredentialModel{}, false, fmt.Errorf("models[%d].name must be a non-empty string", idx)
		}
		entry := CredentialModel{Name: strings.TrimSpace(nameStr)}

		if rawAlias, ok := elem["alias"]; ok && rawAlias != nil {
			aliasStr, okStr := rawAlias.(string)
			if !okStr {
				return CredentialModel{}, false, fmt.Errorf("models[%d].alias must be a string", idx)
			}
			entry.Alias = strings.TrimSpace(aliasStr)
		}
		for _, key := range []string{"display-name", "display_name"} {
			if rawDisplay, ok := elem[key]; ok && rawDisplay != nil {
				displayStr, okStr := rawDisplay.(string)
				if !okStr {
					return CredentialModel{}, false, fmt.Errorf("models[%d].%s must be a string", idx, key)
				}
				if entry.DisplayName == "" {
					entry.DisplayName = strings.TrimSpace(displayStr)
				}
			}
		}
		if rawFork, ok := elem["fork"]; ok && rawFork != nil {
			forkBool, okBool := rawFork.(bool)
			if !okBool {
				return CredentialModel{}, false, fmt.Errorf("models[%d].fork must be a boolean", idx)
			}
			entry.Fork = forkBool
		}
		for _, key := range []string{"force-mapping", "force_mapping"} {
			if rawForce, ok := elem[key]; ok && rawForce != nil {
				forceBool, okBool := rawForce.(bool)
				if !okBool {
					return CredentialModel{}, false, fmt.Errorf("models[%d].%s must be a boolean", idx, key)
				}
				if !entry.ForceMapping {
					entry.ForceMapping = forceBool
				}
			}
		}
		if rawOpenAPI, ok := elem["openapi"]; ok && rawOpenAPI != nil {
			openAPIBool, okBool := rawOpenAPI.(bool)
			if !okBool {
				return CredentialModel{}, false, fmt.Errorf("models[%d].openapi must be a boolean", idx)
			}
			v := openAPIBool
			entry.OpenAPI = &v
		}
		return entry, true, nil
	default:
		return CredentialModel{}, false, fmt.Errorf("models[%d] must be a string or object", idx)
	}
}

// ExtractCredentialModelsFromMetadata leniently extracts custom model definitions
// from credential metadata ("models" first, then legacy "openapi_models"/"openapi-models").
func ExtractCredentialModelsFromMetadata(metadata map[string]any) []CredentialModel {
	if len(metadata) == 0 {
		return nil
	}
	var combined []CredentialModel
	coveredNames := make(map[string]struct{})
	if rawModels, ok := metadata["models"]; ok && rawModels != nil {
		for _, entry := range parseCredentialModelsLenient(rawModels) {
			if name := strings.TrimSpace(entry.Name); name != "" {
				coveredNames[strings.ToLower(name)] = struct{}{}
				combined = append(combined, entry)
			}
		}
	}
	for _, key := range []string{"openapi_models", "openapi-models"} {
		raw, ok := metadata[key]
		if !ok || raw == nil {
			continue
		}
		for _, entry := range parseCredentialModelsLenient(raw) {
			name := strings.TrimSpace(entry.Name)
			if name == "" {
				continue
			}
			if _, exists := coveredNames[strings.ToLower(name)]; exists {
				continue
			}
			coveredNames[strings.ToLower(name)] = struct{}{}
			combined = append(combined, entry)
		}
	}
	return SanitizeCredentialModels(combined)
}

func parseCredentialModelsLenient(raw any) []CredentialModel {
	if raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case string:
		parts := strings.Split(v, ",")
		out := make([]CredentialModel, 0, len(parts))
		for _, part := range parts {
			if name := strings.TrimSpace(part); name != "" {
				out = append(out, CredentialModel{Name: name})
			}
		}
		return out
	case []string:
		out := make([]CredentialModel, 0, len(v))
		for _, item := range v {
			if name := strings.TrimSpace(item); name != "" {
				out = append(out, CredentialModel{Name: name})
			}
		}
		return out
	case []CredentialModel:
		return append([]CredentialModel(nil), v...)
	case []internalconfig.OAuthModelAlias:
		out := make([]CredentialModel, 0, len(v))
		for _, item := range v {
			var openAPI *bool
			if item.OpenAPI != nil {
				val := *item.OpenAPI
				openAPI = &val
			}
			out = append(out, CredentialModel{
				Name:         item.Name,
				Alias:        item.Alias,
				DisplayName:  item.DisplayName,
				Fork:         item.Fork,
				ForceMapping: item.ForceMapping,
				OpenAPI:      openAPI,
			})
		}
		return out
	case []any:
		out := make([]CredentialModel, 0, len(v))
		for _, item := range v {
			switch elem := item.(type) {
			case string:
				if name := strings.TrimSpace(elem); name != "" {
					out = append(out, CredentialModel{Name: name})
				}
			case map[string]any:
				if entry, ok := parseCredentialModelMapLenient(elem); ok {
					out = append(out, entry)
				}
			}
		}
		return out
	default:
		data, errMarshal := json.Marshal(raw)
		if errMarshal != nil {
			return nil
		}
		var items []json.RawMessage
		if errUnmarshal := json.Unmarshal(data, &items); errUnmarshal != nil {
			return nil
		}
		out := make([]CredentialModel, 0, len(items))
		for _, item := range items {
			var strVal string
			if errStr := json.Unmarshal(item, &strVal); errStr == nil {
				if name := strings.TrimSpace(strVal); name != "" {
					out = append(out, CredentialModel{Name: name})
				}
				continue
			}
			var obj map[string]any
			if errObj := json.Unmarshal(item, &obj); errObj == nil {
				if entry, ok := parseCredentialModelMapLenient(obj); ok {
					out = append(out, entry)
				}
			}
		}
		return out
	}
}

func parseCredentialModelMapLenient(elem map[string]any) (CredentialModel, bool) {
	if elem == nil {
		return CredentialModel{}, false
	}
	name, _ := elem["name"].(string)
	name = strings.TrimSpace(name)
	if name == "" {
		return CredentialModel{}, false
	}
	entry := CredentialModel{Name: name}
	if alias, ok := elem["alias"].(string); ok {
		entry.Alias = strings.TrimSpace(alias)
	}
	for _, key := range []string{"display-name", "display_name"} {
		if dn, ok := elem[key].(string); ok && strings.TrimSpace(dn) != "" {
			entry.DisplayName = strings.TrimSpace(dn)
			break
		}
	}
	if fork, ok := parseBoolAny(elem["fork"]); ok {
		entry.Fork = fork
	}
	for _, key := range []string{"force-mapping", "force_mapping"} {
		if fm, ok := parseBoolAny(elem[key]); ok {
			entry.ForceMapping = fm
			break
		}
	}
	if openAPI, ok := parseBoolAny(elem["openapi"]); ok {
		v := openAPI
		entry.OpenAPI = &v
	}
	return entry, true
}

// CredentialModelsFromAttributes decodes sanitized custom models from auth attributes.
// When the canonical custom_models attribute is present, it is authoritative and legacy
// openapi_models is not re-merged (avoiding duplicate bare entries for aliased models).
func CredentialModelsFromAttributes(attributes map[string]string) []CredentialModel {
	if len(attributes) == 0 {
		return nil
	}
	if raw := strings.TrimSpace(attributes[AttributeCustomModels]); raw != "" {
		var decoded []CredentialModel
		if errUnmarshal := json.Unmarshal([]byte(raw), &decoded); errUnmarshal == nil {
			return SanitizeCredentialModels(decoded)
		}
	}
	if rawLegacy := strings.TrimSpace(attributes["openapi_models"]); rawLegacy != "" {
		var legacy []CredentialModel
		for _, part := range strings.Split(rawLegacy, ",") {
			if name := strings.TrimSpace(part); name != "" {
				legacy = append(legacy, CredentialModel{Name: name})
			}
		}
		return SanitizeCredentialModels(legacy)
	}
	return nil
}

// CredentialModelsForAuth returns all sanitized per-credential custom models from
// runtime attributes (preferred when synced) or credential metadata.
func CredentialModelsForAuth(auth *Auth) []CredentialModel {
	if auth == nil {
		return nil
	}
	if len(auth.Attributes) > 0 && strings.TrimSpace(auth.Attributes[AttributeCustomModels]) != "" {
		return CredentialModelsFromAttributes(auth.Attributes)
	}
	if len(auth.Metadata) > 0 {
		if fromMeta := ExtractCredentialModelsFromMetadata(auth.Metadata); len(fromMeta) > 0 {
			return fromMeta
		}
	}
	return CredentialModelsFromAttributes(auth.Attributes)
}

// ExtractOAuthModelAliasesFromMetadata reads per-account model aliases from OAuth JSON metadata.
// "model_aliases" is canonical; "model-aliases" remains a legacy alias.
// Entries under "models" that specify both "name" and a distinct "alias" are also accepted.
func ExtractOAuthModelAliasesFromMetadata(metadata map[string]any) []internalconfig.OAuthModelAlias {
	if len(metadata) == 0 {
		return nil
	}
	var combined []internalconfig.OAuthModelAlias
	for _, key := range []string{"model_aliases", "model-aliases", "models"} {
		raw, ok := metadata[key]
		if !ok || raw == nil {
			continue
		}
		data, errMarshal := json.Marshal(raw)
		if errMarshal != nil {
			continue
		}
		var items []json.RawMessage
		if errUnmarshal := json.Unmarshal(data, &items); errUnmarshal != nil {
			continue
		}
		for _, item := range items {
			var alias internalconfig.OAuthModelAlias
			if errUnmarshal := json.Unmarshal(item, &alias); errUnmarshal != nil {
				continue
			}
			combined = append(combined, alias)
		}
	}
	return sanitizeOAuthModelAliases(combined)
}

// VertexOpenAPIOverride returns the explicit credential-level Vertex OpenAPI flag
// when configured, distinguishing false from unset.
func (a *Auth) VertexOpenAPIOverride() (bool, bool) {
	if a == nil {
		return false, false
	}
	if a.Attributes != nil {
		if raw := strings.TrimSpace(a.Attributes["openapi"]); raw != "" {
			if parsed, errParse := strconv.ParseBool(strings.ToLower(raw)); errParse == nil {
				return parsed, true
			}
		}
	}
	if a.Metadata != nil {
		if raw, ok := a.Metadata["openapi"]; ok && raw != nil {
			return parseBoolAny(raw)
		}
	}
	return false, false
}

// VertexOpenAPILocationOverride returns the explicit credential-level Vertex OpenAPI location.
func (a *Auth) VertexOpenAPILocationOverride() string {
	if a == nil {
		return ""
	}
	if a.Attributes != nil {
		if loc := strings.TrimSpace(a.Attributes["openapi_location"]); loc != "" {
			return loc
		}
	}
	if a.Metadata != nil {
		for _, key := range []string{"openapi_location", "openapi-location"} {
			if loc, ok := a.Metadata[key].(string); ok && strings.TrimSpace(loc) != "" {
				return strings.TrimSpace(loc)
			}
		}
	}
	return ""
}

// ApplyCredentialModelEntriesMetadata synchronizes model entries and legacy names
// without changing independently managed aliases or provider settings.
func ApplyCredentialModelEntriesMetadata(auth *Auth, metadata map[string]any) {
	if auth == nil {
		return
	}
	source := metadata
	if source == nil {
		source = auth.Metadata
	}

	models := ExtractCredentialModelsFromMetadata(source)
	if len(models) == 0 {
		if auth.Attributes != nil {
			delete(auth.Attributes, AttributeCustomModels)
			delete(auth.Attributes, "openapi_models")
		}
	} else {
		if auth.Attributes == nil {
			auth.Attributes = make(map[string]string)
		}
		if data, errMarshal := json.Marshal(models); errMarshal == nil {
			auth.Attributes[AttributeCustomModels] = string(data)
		}
		names := make([]string, 0, len(models))
		seenName := make(map[string]struct{}, len(models))
		for _, entry := range models {
			key := strings.ToLower(entry.Name)
			if _, exists := seenName[key]; exists {
				continue
			}
			seenName[key] = struct{}{}
			names = append(names, entry.Name)
		}
		if len(names) > 0 {
			auth.Attributes["openapi_models"] = strings.Join(names, ",")
		} else {
			delete(auth.Attributes, "openapi_models")
		}
	}
}

// ApplyAuthCustomModelsMetadata also projects aliases and Vertex OpenAPI settings.
func ApplyAuthCustomModelsMetadata(auth *Auth, metadata map[string]any) {
	if auth == nil {
		return
	}
	source := metadata
	if source == nil {
		source = auth.Metadata
	}
	ApplyCredentialModelEntriesMetadata(auth, source)
	aliases := ExtractOAuthModelAliasesFromMetadata(source)
	if len(aliases) == 0 {
		aliases = PluginOAuthModelAliasesFromAttributes(auth.Attributes)
	}
	SetOAuthModelAliasesAttribute(auth, aliases)

	if strings.EqualFold(strings.TrimSpace(auth.Provider), "vertex") {
		ApplyVertexOpenAPISettingsMetadata(auth, source)
	}
}

// ApplyVertexOpenAPISettingsMetadata synchronizes Vertex credential-level and model-level
// OpenAPI settings from metadata onto auth.Attributes.
func ApplyVertexOpenAPISettingsMetadata(auth *Auth, metadata map[string]any) {
	if auth == nil || !strings.EqualFold(strings.TrimSpace(auth.Provider), "vertex") {
		return
	}
	if len(metadata) == 0 {
		if auth.Attributes != nil {
			delete(auth.Attributes, "openapi")
			delete(auth.Attributes, "openapi_location")
			delete(auth.Attributes, AttributeVertexModelOpenAPI)
		}
		return
	}
	if auth.Attributes == nil {
		auth.Attributes = make(map[string]string)
	}

	if parsed, ok := parseBoolAny(metadata["openapi"]); ok {
		auth.Attributes["openapi"] = strconv.FormatBool(parsed)
	} else {
		delete(auth.Attributes, "openapi")
	}

	location := ""
	for _, key := range []string{"openapi_location", "openapi-location"} {
		if raw, ok := metadata[key].(string); ok && strings.TrimSpace(raw) != "" {
			location = strings.TrimSpace(raw)
			break
		}
	}
	if location != "" {
		auth.Attributes["openapi_location"] = location
	} else {
		delete(auth.Attributes, "openapi_location")
	}

	var rules []internalconfig.OAuthModelAlias
	seenAlias := make(map[string]struct{})
	seenNameOnly := make(map[string]struct{})
	for _, key := range []string{"model_aliases", "model-aliases", "models"} {
		raw, ok := metadata[key]
		if !ok || raw == nil {
			continue
		}
		data, errMarshal := json.Marshal(raw)
		if errMarshal != nil {
			continue
		}
		var items []json.RawMessage
		if errUnmarshal := json.Unmarshal(data, &items); errUnmarshal != nil {
			continue
		}
		for _, item := range items {
			var rule internalconfig.OAuthModelAlias
			if errUnmarshal := json.Unmarshal(item, &rule); errUnmarshal != nil {
				continue
			}
			rule.Name = strings.TrimSpace(rule.Name)
			rule.Alias = strings.TrimSpace(rule.Alias)
			if rule.Name == "" {
				continue
			}
			if rule.Alias != "" && !strings.EqualFold(rule.Name, rule.Alias) {
				aliasKey := strings.ToLower(rule.Alias)
				if _, exists := seenAlias[aliasKey]; exists {
					continue
				}
				seenAlias[aliasKey] = struct{}{}
			} else if rule.OpenAPI != nil {
				nameKey := strings.ToLower(rule.Name)
				if _, exists := seenNameOnly[nameKey]; exists {
					continue
				}
				seenNameOnly[nameKey] = struct{}{}
			} else {
				continue
			}
			if rule.OpenAPI != nil {
				rules = append(rules, rule)
			}
		}
	}
	if len(rules) > 0 {
		if data, errMarshal := json.Marshal(rules); errMarshal == nil {
			auth.Attributes[AttributeVertexModelOpenAPI] = string(data)
		}
	} else {
		delete(auth.Attributes, AttributeVertexModelOpenAPI)
	}
}

// AppendOAuthCustomModels appends per-credential custom models (and optional extra
// model names, such as Vertex oauth-model-alias upstream names) to baseModels for
// non-API-key credentials. Custom models are marked UserDefined so thinking configs
// pass through without rejection for unlisted upstream model IDs.
func AppendOAuthCustomModels(provider, authKind string, auth *Auth, baseModels []*registry.ModelInfo, extraNames []string) []*registry.ModelInfo {
	if auth == nil || strings.EqualFold(strings.TrimSpace(authKind), AuthKindAPIKey) {
		return baseModels
	}
	customModels := CredentialModelsForAuth(auth)
	if len(customModels) == 0 && len(extraNames) == 0 {
		return baseModels
	}

	out := make([]*registry.ModelInfo, 0, len(baseModels)+len(customModels)+len(extraNames))
	seen := make(map[string]int, len(baseModels)+len(customModels)+len(extraNames))
	for _, model := range baseModels {
		if model == nil {
			continue
		}
		out = append(out, model)
		if id := strings.ToLower(strings.TrimSpace(model.ID)); id != "" {
			if _, exists := seen[id]; !exists {
				seen[id] = len(out) - 1
			}
		}
	}

	now := time.Now().Unix()
	normProvider := strings.ToLower(strings.TrimSpace(provider))
	if normProvider == "" {
		normProvider = strings.ToLower(strings.TrimSpace(auth.Provider))
	}

	addEntry := func(name, alias, displayName string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		key := strings.ToLower(name)
		hasDistinctAlias := alias != "" && alias != name
		if idx, exists := seen[key]; exists {
			if !hasDistinctAlias && displayName != "" && out[idx] != nil && out[idx].DisplayName != displayName {
				cloned := *out[idx]
				cloned.DisplayName = displayName
				out[idx] = &cloned
			}
			return
		}

		ownedBy, modelType := defaultOAuthCustomModelIdentity(normProvider, name, baseModels)
		resolvedDisplayName := name
		if !hasDistinctAlias && displayName != "" {
			resolvedDisplayName = displayName
		}
		info := &registry.ModelInfo{
			ID:              name,
			MetadataModelID: name,
			Object:          "model",
			Created:         now,
			OwnedBy:         ownedBy,
			Type:            modelType,
			DisplayName:     resolvedDisplayName,
			UserDefined:     true,
		}
		if resolved := modelconfig.ResolveModelInfo(name, modelType); resolved.Thinking != nil {
			info.Thinking = resolved.Thinking
		}
		if staticInfo := registry.LookupStaticModelInfoByChannel(name, normProvider); staticInfo != nil && staticInfo.NativeCapabilities != nil {
			capabilities := *staticInfo.NativeCapabilities
			if staticInfo.NativeCapabilities.WebSearch != nil {
				webSearch := *staticInfo.NativeCapabilities.WebSearch
				capabilities.WebSearch = &webSearch
			}
			info.NativeCapabilities = &capabilities
		}
		seen[key] = len(out)
		out = append(out, info)
	}

	for _, entry := range customModels {
		addEntry(entry.Name, entry.Alias, entry.DisplayName)
	}
	for _, extraName := range extraNames {
		addEntry(extraName, "", "")
	}

	return out
}

func defaultOAuthCustomModelIdentity(provider, modelName string, baseModels []*registry.ModelInfo) (ownedBy, modelType string) {
	switch provider {
	case "vertex":
		ownedBy = "google"
		if pub := extractVertexModelPublisher(modelName); pub != "" {
			ownedBy = pub
		}
		return ownedBy, "vertex"
	case "gemini", "gemini-interactions", "aistudio":
		return "google", provider
	case "antigravity":
		return "antigravity", "antigravity"
	case "claude":
		return "anthropic", "claude"
	case "codex":
		return "openai", "openai"
	case "kimi", "kimi-ai", "kimi.ai", "kimi.com":
		return "moonshot", "kimi"
	case "xai":
		return "xai", "xai"
	case "devin":
		return "cognition", "devin"
	case "meta":
		return "meta", "meta"
	default:
		for _, m := range baseModels {
			if m == nil {
				continue
			}
			if ownedBy == "" && strings.TrimSpace(m.OwnedBy) != "" {
				ownedBy = strings.TrimSpace(m.OwnedBy)
			}
			if modelType == "" && strings.TrimSpace(m.Type) != "" {
				modelType = strings.TrimSpace(m.Type)
			}
			if ownedBy != "" && modelType != "" {
				break
			}
		}
		if ownedBy == "" {
			ownedBy = provider
		}
		if modelType == "" {
			modelType = provider
		}
		return ownedBy, modelType
	}
}

func extractVertexModelPublisher(modelName string) string {
	base := strings.TrimSpace(thinking.ParseSuffix(modelName).ModelName)
	if base == "" {
		base = strings.TrimSpace(modelName)
	}
	lower := strings.ToLower(base)
	if strings.HasPrefix(lower, "publishers/") {
		rest := strings.TrimSpace(base[len("publishers/"):])
		if pub, tail, ok := strings.Cut(rest, "/"); ok && strings.TrimSpace(pub) != "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(tail)), "models/") {
			return strings.TrimSpace(pub)
		}
	}
	if strings.HasPrefix(lower, "models/") {
		return "google"
	}
	if pub, modelID, ok := strings.Cut(base, "/"); ok {
		pub = strings.TrimSpace(pub)
		modelID = strings.TrimSpace(modelID)
		if pub != "" && modelID != "" {
			return pub
		}
	}
	return "google"
}
