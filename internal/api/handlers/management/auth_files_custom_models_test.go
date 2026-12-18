package management

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MoeForge/moego/json"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	fileauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/auth"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestPatchAndListAuthFileCustomModelsV8(t *testing.T) {
	gin.SetMode(gin.TestMode)
	authDir := t.TempDir()
	fileName := "vertex-account.json"
	filePath := filepath.Join(authDir, fileName)
	initialPayload := `{
		"type": "vertex",
		"project_id": "demo-proj",
		"location": "us-central1",
		"openapi_models": ["legacy/model-a"],
		"service_account": {"client_email": "sa@demo.iam.gserviceaccount.com"}
	}`
	if errWrite := os.WriteFile(filePath, []byte(initialPayload), 0o600); errWrite != nil {
		t.Fatalf("write initial auth file: %v", errWrite)
	}

	store := fileauth.NewFileTokenStore()
	store.SetBaseDir(authDir)
	manager := coreauth.NewManager(store, nil, nil)
	record := &coreauth.Auth{
		ID:       fileName,
		FileName: fileName,
		Provider: "vertex",
		Status:   coreauth.StatusActive,
		Attributes: map[string]string{
			"path":           filePath,
			"openapi_models": "legacy/model-a",
		},
		Metadata: map[string]any{
			"type":           "vertex",
			"project_id":     "demo-proj",
			"location":       "us-central1",
			"openapi_models": []any{"legacy/model-a"},
		},
	}
	if _, errReg := manager.Register(context.Background(), record); errReg != nil {
		t.Fatalf("register auth: %v", errReg)
	}

	h := NewHandlerWithoutConfigFilePath(&config.Config{AuthDir: authDir}, manager)

	// Patch custom models + Vertex OpenAPI settings.
	patchBody := `{
		"name": "vertex-account.json",
		"openapi": true,
		"openapi_location": "global",
		"models": [
			{"name": "gemini-3.5-pro-preview"},
			{"name": "deepseek-ai/deepseek-v4.1-flash-maas", "alias": "ds-flash", "fork": true, "openapi": true}
		]
	}`
	wPatch := httptest.NewRecorder()
	cPatch, _ := gin.CreateTestContext(wPatch)
	cPatch.Request = httptest.NewRequest(http.MethodPatch, "/v8/management/credentials/fields", strings.NewReader(patchBody))
	cPatch.Request.Header.Set("Content-Type", "application/json")
	h.PatchAuthFileFields(cPatch)
	if wPatch.Code != http.StatusOK {
		t.Fatalf("PATCH status = %d, body = %s", wPatch.Code, wPatch.Body.String())
	}

	updated, ok := manager.GetByID(fileName)
	if !ok || updated == nil {
		t.Fatal("updated auth missing")
	}
	if _, hasLegacy := updated.Metadata["openapi_models"]; hasLegacy {
		t.Fatalf("expected legacy openapi_models to be cleared when models is patched")
	}
	if updated.Attributes["openapi"] != "true" || updated.Attributes["openapi_location"] != "global" {
		t.Fatalf("unexpected vertex openapi attributes: %v", updated.Attributes)
	}
	if updated.Attributes[coreauth.AttributeCustomModels] == "" || updated.Attributes["model_aliases"] == "" || updated.Attributes[coreauth.AttributeVertexModelOpenAPI] == "" {
		t.Fatalf("expected custom model attributes to be synced, got %v", updated.Attributes)
	}

	// GET v8 exposes models, openapi, openapi_location; v0 does not.
	wV8 := httptest.NewRecorder()
	cV8, _ := gin.CreateTestContext(wV8)
	cV8.Set(ConfigV8ContextKey, true)
	cV8.Request = httptest.NewRequest(http.MethodGet, "/v8/management/credentials", nil)
	h.ListAuthFiles(cV8)
	if wV8.Code != http.StatusOK {
		t.Fatalf("GET v8 status = %d, body = %s", wV8.Code, wV8.Body.String())
	}
	var listResp struct {
		Files []map[string]any `json:"files"`
	}
	if errUnmarshal := json.Unmarshal(wV8.Body.Bytes(), &listResp); errUnmarshal != nil {
		t.Fatalf("unmarshal v8 list: %v", errUnmarshal)
	}
	if len(listResp.Files) != 1 {
		t.Fatalf("len(files) = %d, want 1", len(listResp.Files))
	}
	entry := listResp.Files[0]
	if entry["openapi"] != true || entry["openapi_location"] != "global" {
		t.Fatalf("v8 entry missing vertex openapi fields: %#v", entry)
	}
	rawModels, okModels := entry["models"].([]any)
	if !okModels || len(rawModels) != 2 {
		t.Fatalf("v8 entry models = %#v, want 2 entries", entry["models"])
	}

	wV0 := httptest.NewRecorder()
	cV0, _ := gin.CreateTestContext(wV0)
	cV0.Request = httptest.NewRequest(http.MethodGet, "/v0/management/auth-files", nil)
	h.ListAuthFiles(cV0)
	var v0Resp struct {
		Files []map[string]any `json:"files"`
	}
	if errUnmarshal := json.Unmarshal(wV0.Body.Bytes(), &v0Resp); errUnmarshal != nil {
		t.Fatalf("unmarshal v0 list: %v", errUnmarshal)
	}
	if _, leaked := v0Resp.Files[0]["models"]; leaked {
		t.Fatalf("v0 response must not expose new v8 models field: %#v", v0Resp.Files[0])
	}

	// Clearing models removes custom_models & legacy openapi_models cleanly.
	wClear := httptest.NewRecorder()
	cClear, _ := gin.CreateTestContext(wClear)
	cClear.Request = httptest.NewRequest(http.MethodPatch, "/v8/management/credentials/fields", strings.NewReader(`{"name":"vertex-account.json","models":null,"openapi":null,"openapi_location":null}`))
	cClear.Request.Header.Set("Content-Type", "application/json")
	h.PatchAuthFileFields(cClear)
	if wClear.Code != http.StatusOK {
		t.Fatalf("clear PATCH status = %d, body = %s", wClear.Code, wClear.Body.String())
	}
	cleared, _ := manager.GetByID(fileName)
	if got := coreauth.CredentialModelsForAuth(cleared); len(got) != 0 {
		t.Fatalf("expected cleared models to be empty, got %#v", got)
	}
	if _, exists := cleared.Attributes["openapi"]; exists {
		t.Fatalf("expected cleared openapi attribute, got %q", cleared.Attributes["openapi"])
	}

	// Invalid models patch is rejected with 400.
	wBad := httptest.NewRecorder()
	cBad, _ := gin.CreateTestContext(wBad)
	cBad.Request = httptest.NewRequest(http.MethodPatch, "/v8/management/credentials/fields", strings.NewReader(`{"name":"vertex-account.json","models":[{"alias":"no-name"}]}`))
	cBad.Request.Header.Set("Content-Type", "application/json")
	h.PatchAuthFileFields(cBad)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid models payload, got %d: %s", wBad.Code, wBad.Body.String())
	}
}

func TestSyncAuthFileModels_PreservesCustomModels(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{AuthDir: t.TempDir()}
	manager := coreauth.NewManager(nil, nil, nil)
	h := NewHandlerWithoutConfigFilePath(cfg, manager)

	vertexAuth := &coreauth.Auth{
		ID:       "vertex-sync-custom",
		FileName: "vertex-sync-custom.json",
		Provider: "vertex",
		Status:   coreauth.StatusActive,
		Attributes: map[string]string{
			"auth_kind": "oauth",
		},
		Metadata: map[string]any{
			"type": "vertex",
			"models": []coreauth.CredentialModel{
				{Name: "gemini-3.5-pro-unlisted"},
				{Name: "deepseek-ai/deepseek-v4.1-flash-maas", Alias: "ds-sync-alias"},
			},
		},
	}
	coreauth.ApplyAuthCustomModelsMetadata(vertexAuth, vertexAuth.Metadata)
	t.Cleanup(func() {
		registry.GetGlobalRegistry().UnregisterClient(vertexAuth.ID)
	})
	if _, errReg := manager.Register(context.Background(), vertexAuth); errReg != nil {
		t.Fatalf("register auth: %v", errReg)
	}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v8/management/credentials/models/sync", strings.NewReader(`{"name":"vertex-sync-custom.json"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	h.SyncAuthFileModels(c)

	if w.Code != http.StatusOK {
		t.Fatalf("SyncAuthFileModels status = %d, body = %s", w.Code, w.Body.String())
	}
	if !registry.GetGlobalRegistry().ClientSupportsModel(vertexAuth.ID, "gemini-3.5-pro-unlisted") {
		t.Fatal("expected synced vertex auth to retain custom model gemini-3.5-pro-unlisted")
	}
	if !registry.GetGlobalRegistry().ClientSupportsModel(vertexAuth.ID, "ds-sync-alias") {
		t.Fatal("expected synced vertex auth to retain custom aliased model ds-sync-alias")
	}
}
