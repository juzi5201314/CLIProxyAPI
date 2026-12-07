package modeldetection

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor"
	_ "github.com/router-for-me/CLIProxyAPI/v8/internal/translator"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/watcher/synthesizer"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestTargetsIncludeUnusedModelsFromEachProvider(t *testing.T) {
	manager := coreauth.NewManager(nil, nil, nil)
	models := registry.GetGlobalRegistry()
	for _, auth := range []*coreauth.Auth{
		{ID: "detection-codex", Provider: "codex", Label: "Codex"},
		{ID: "detection-compatible", Provider: "openai-compatibility", Label: "Claude vendor", Attributes: map[string]string{"compat_name": "Claude vendor", "provider_key": "claude vendor"}},
		{ID: "detection-disabled", Provider: "claude", Disabled: true, RequiresSignIn: true},
	} {
		if _, err := manager.Register(t.Context(), auth); err != nil {
			t.Fatal(err)
		}
		models.RegisterClient(auth.ID, auth.RoutingProvider(), []*registry.ModelInfo{{ID: "unused-model"}})
		t.Cleanup(func() { models.UnregisterClient(auth.ID) })
	}
	runner := NewRunner(handlers.NewBaseAPIHandlers(nil, manager), nil, "", nil, nil)
	targets, credentials, err := runner.Targets()
	if err != nil {
		t.Fatal(err)
	}
	if len(credentials) != 2 {
		t.Fatalf("credentials = %+v", credentials)
	}
	registered := make(map[string]string)
	for _, target := range targets {
		if !target.Unpublished {
			registered[target.ID] = target.Protocol
		}
	}
	if len(registered) != 2 || registered["Claude vendor/unused-model"] != "chat_completions" ||
		registered["Codex/unused-model"] != "responses" {
		t.Fatalf("registered targets = %+v", registered)
	}
}

func TestInferProtocol(t *testing.T) {
	tests := []struct {
		provider string
		want     string
	}{
		{provider: "codex", want: "responses"},
		{provider: "claude", want: "messages"},
		{provider: "vertex", want: "gemini"},
		{provider: "openai-compat", want: "chat_completions"},
	}
	for _, test := range tests {
		if got := inferProtocol(test.provider); got != test.want {
			t.Errorf("inferProtocol(%q) = %q, want %q", test.provider, got, test.want)
		}
	}
}

func TestBuildRequestBody(t *testing.T) {
	tests := []struct {
		protocol   string
		promptPath string
		streamPath string
		effortPath string
	}{
		{protocol: "responses", promptPath: "input.0.content", streamPath: "stream", effortPath: "reasoning.effort"},
		{protocol: "chat_completions", promptPath: "messages.0.content", streamPath: "stream", effortPath: "reasoning_effort"},
		{protocol: "messages", promptPath: "messages.0.content", streamPath: "stream", effortPath: "output_config.effort"},
		{protocol: "gemini", promptPath: "contents.0.parts.0.text", effortPath: "generationConfig.thinkingConfig.thinkingLevel"},
	}
	for _, test := range tests {
		t.Run(test.protocol, func(t *testing.T) {
			body, err := buildRequestBody(test.protocol, "vendor/model", "challenge text", true, "high")
			if err != nil {
				t.Fatal(err)
			}
			if got := ojson.GetBytesNoCopy(body, test.promptPath).String(); got != "challenge text" {
				t.Errorf("challenge = %q, want the generated prompt", got)
			}
			if got := ojson.GetBytesNoCopy(body, test.effortPath).String(); got != "high" {
				t.Errorf("effort = %q, want high", got)
			}
			if test.streamPath != "" && !ojson.GetBytesNoCopy(body, test.streamPath).Bool() {
				t.Errorf("stream = false, want true")
			}
		})
	}
}

func TestResponseText(t *testing.T) {
	tests := []struct {
		protocol string
		body     string
		want     string
	}{
		{"responses", `{"id":"r1","model":"m1","output_text":"1, 2, 3"}`, "1, 2, 3"},
		{"chat_completions", `{"choices":[{"message":{"content":"1, 2, 3"}}]}`, "1, 2, 3"},
		{"messages", `{"content":[{"type":"text","text":"1, 2, 3"}]}`, "1, 2, 3"},
		{"gemini", `{"candidates":[{"content":{"parts":[{"thought":true,"text":"1, 2"},{"text":"3, 4"}]}}]}`, "3, 4"},
	}
	for _, test := range tests {
		text, _, _ := responseText(test.protocol, []byte(test.body))
		if text != test.want {
			t.Errorf("responseText(%s) = %q, want %q", test.protocol, text, test.want)
		}
	}
}

func TestConsumeResponseStreamFrames(t *testing.T) {
	var answer strings.Builder
	model, id := "", ""
	status := streamStatus{}
	pending := []byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"1, 2\"}\n\n" +
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
	consumeStreamFrames(&pending, "responses", &answer, &model, &id, &status)
	if got := answer.String(); got != "1, 2" {
		t.Fatalf("stream text = %q, want %q", got, "1, 2")
	}
	if !status.completed || status.error != "" {
		t.Fatalf("stream completion = %t, error %q", status.completed, status.error)
	}
	if len(pending) != 0 {
		t.Fatalf("unconsumed stream data = %q", pending)
	}
}

func TestResponsesStreamReadsCodexLineChunks(t *testing.T) {
	var answer strings.Builder
	var model, id string
	var status streamStatus
	var pending []byte
	for _, chunk := range []string{
		`data: {"type":"response.created","response":{"id":"resp_test","model":"gpt-6.2-sol"}}`,
		": keep-alive",
		"event: response.output_text.delta",
		`data: {"type":"response.output_text.delta","delta":"42, "}`,
		"event: response.output_text.delta",
		": keep-alive",
		`data: {"delta":"314"}`,
		"event: response.completed",
		`data: {"type":"response.completed","response":{"status":"completed"}}`,
	} {
		consumeStreamChunk(&pending, []byte(chunk), "responses", &answer, &model, &id, &status)
	}
	if answer.String() != "42, 314" || !status.completed || status.error != "" || len(pending) != 0 {
		t.Fatalf("text = %q, status = %+v, pending = %d bytes", answer.String(), status, len(pending))
	}
	if model != "gpt-6.2-sol" || id != "resp_test" {
		t.Fatalf("model = %q, response ID = %q", model, id)
	}
}

func TestDetectionSampleThroughCodexExecutor(t *testing.T) {
	const model = "gpt-6.2-sol"
	numbers := strings.TrimSpace(strings.Repeat("42 ", 300))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/responses" {
			t.Errorf("unexpected upstream request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if _, err := fmt.Fprintf(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_test\",\"model\":%q}}\n\n"+
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":%q}\n\n"+
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_test\",\"status\":\"completed\",\"output\":[],\"usage\":{\"output_tokens\":300}}}\n\n", model, numbers); err != nil {
			t.Errorf("write SSE: %v", err)
		}
	}))
	defer upstream.Close()

	cfg := &config.Config{}
	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(executor.NewCodexExecutor(cfg))
	auth := &coreauth.Auth{ID: t.Name(), Provider: "codex", Attributes: map[string]string{"base_url": upstream.URL, "api_key": "test"}}
	if _, err := manager.Register(t.Context(), auth); err != nil {
		t.Fatal(err)
	}
	models := registry.GetGlobalRegistry()
	models.RegisterClient(auth.ID, auth.Provider, []*registry.ModelInfo{{ID: model}})
	defer models.UnregisterClient(auth.ID)

	runner := NewRunner(handlers.NewBaseAPIHandlers(&cfg.SDKConfig, manager), nil, "", nil, nil)
	sample := runner.requestSample(t.Context(), Target{AuthID: auth.ID, Provider: auth.Provider, Model: model},
		lmfpd.Challenge{Prompt: "Choose 300 integers.", ExpectedCount: 300}, "responses", Options{Stream: true}, nil)
	if sample.State != "complete" || sample.Count != 300 || sample.RawText != numbers {
		t.Fatalf("state = %q, count = %d, error = %v", sample.State, sample.Count, sample.Error)
	}
}

func TestUnpublishedDetectionKeepsModelOutOfPublicRouting(t *testing.T) {
	const model = "gpt-6.2-sol"
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	releaseUpstream := sync.OnceFunc(func() { close(release) })
	numbers := strings.TrimSpace(strings.Repeat("42 ", 300))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || ojson.GetBytesNoCopy(body, "model").String() != model {
			t.Errorf("unexpected upstream model: %v", err)
		}
		select {
		case started <- struct{}{}:
		default:
			t.Error("public request reached the upstream")
		}
		<-release
		w.Header().Set("Content-Type", "text/event-stream")
		if _, err := fmt.Fprintf(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":%q}\n\n"+
			"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\n\n", numbers); err != nil {
			t.Errorf("write SSE: %v", err)
		}
	}))
	defer upstream.Close()
	defer releaseUpstream()

	cfg := &config.Config{}
	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(executor.NewCodexExecutor(cfg))
	auth := &coreauth.Auth{ID: t.Name(), Provider: "codex", Attributes: map[string]string{
		"base_url": upstream.URL, "api_key": "test", "excluded_models": model,
	}}
	if _, err := manager.Register(t.Context(), auth); err != nil {
		t.Fatal(err)
	}
	models := registry.GetGlobalRegistry()
	models.RegisterClient(auth.ID, auth.Provider, []*registry.ModelInfo{{ID: "gpt-6.1-sol"}})
	defer models.UnregisterClient(auth.ID)
	base := handlers.NewBaseAPIHandlers(&cfg.SDKConfig, manager)
	runner := NewRunner(base, nil, "", nil, nil)
	var selected Target
	targets, _, err := runner.Targets()
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range targets {
		if target.AuthID == auth.ID && target.Model == model {
			selected = target
			break
		}
	}
	if !selected.Unpublished {
		t.Fatalf("excluded target not offered as unpublished: %+v", selected)
	}
	if manual, err := runner.findTarget(RunRequest{AuthID: auth.ID, Model: model}); err != nil || !manual.Unpublished {
		t.Fatalf("manual target unpublished = %t, err = %v", manual.Unpublished, err)
	}

	assertUnavailable := func() {
		t.Helper()
		for _, registered := range models.GetModelsForClient(auth.ID) {
			if registered.ID == model {
				t.Fatalf("detected model %q appeared in the public registry", model)
			}
		}
		if _, err := base.ExecuteModel(t.Context(), handlers.ModelExecutionRequest{
			Model: model, EntryProtocol: "openai-response", Body: []byte(`{"model":"gpt-6.2-sol","input":"hello"}`),
		}); err == nil {
			t.Fatal("ordinary model execution was accepted")
		}
	}
	assertUnavailable()
	type result struct {
		sample lmfpd.Sample
		phases []string
	}
	finished := make(chan result, 1)
	go func() {
		var phases []string
		sample := runner.requestSample(t.Context(), selected, lmfpd.Challenge{Prompt: "Choose 300 integers.", ExpectedCount: 300},
			"responses", Options{Stream: true}, func(phase string, count int) {
				phases = append(phases, phase)
			})
		finished <- result{sample, phases}
	}()
	select {
	case <-started:
	case run := <-finished:
		t.Fatalf("probe ended before upstream was reached: %+v", run.sample)
	case <-time.After(5 * time.Second):
		t.Fatal("probe did not reach the upstream")
	}
	assertUnavailable()
	releaseUpstream()
	run := <-finished
	if run.sample.State != "complete" || run.sample.Count != 300 || len(run.phases) == 0 || run.phases[0] != "streaming" {
		t.Fatalf("sample state = %q, count = %d, phases = %v, error = %v", run.sample.State, run.sample.Count, run.phases, run.sample.Error)
	}
	assertUnavailable()
}

func TestDisabledProviderDetectionUsesOnlyTheSelectedCredential(t *testing.T) {
	const model = "disabled-provider-upstream-model"
	for _, source := range []string{"config", "credential"} {
		t.Run(source, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			releaseUpstream := sync.OnceFunc(func() { close(release) })
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" ||
					ojson.GetBytesNoCopy(body, "model").String() != model {
					t.Errorf("unexpected probe request, path = %s, read error = %v", r.URL.Path, err)
				}
				if source == "config" && (ojson.GetBytesNoCopy(body, "max_tokens").Exists() || ojson.GetBytesNoCopy(body, "max_completion_tokens").Int() != 321) {
					t.Errorf("probe did not normalize max_tokens before applying the payload override: %s", body)
				}
				close(started)
				<-release
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"id":"probe","model":"disabled-provider-upstream-model","choices":[{"message":{"role":"assistant","content":"42"},"finish_reason":"stop"}]}`)
			}))
			defer upstream.Close()
			defer releaseUpstream()

			const name = "Disabled provider"
			cfg := &config.Config{}
			manager := coreauth.NewManager(nil, nil, nil)
			if source == "config" {
				cfg.OpenAICompatibility = []config.OpenAICompatibility{{
					Name: name, Disabled: true, BaseURL: upstream.URL,
					APIKeyEntries: []config.OpenAICompatibilityAPIKey{{APIKey: "test-key"}},
					Models:        []config.OpenAICompatibilityModel{{Name: model, Alias: "public-alias", UseMaxCompletionTokens: true}},
				}}
				cfg.Payload.Override = []config.PayloadRule{{
					Models: []config.PayloadModelRule{{Name: model}},
					Params: map[string]any{"max_completion_tokens": 321},
				}}
				auths, err := synthesizer.NewConfigSynthesizer().Synthesize(&synthesizer.SynthesisContext{
					Config: cfg, IDGenerator: synthesizer.NewStableIDGenerator(),
				})
				if err != nil || len(auths) != 0 {
					t.Fatalf("ordinary config synthesis returned %d credentials, err = %v", len(auths), err)
				}
			} else {
				_, err := manager.Register(t.Context(), &coreauth.Auth{
					ID: "disabled-provider.json", Provider: "openai-compatibility", Label: name,
					Disabled: true, Status: coreauth.StatusDisabled, Attributes: map[string]string{
						"source": "file", "base_url": upstream.URL, "api_key": "test-key", "excluded_models": model,
					},
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			base := handlers.NewBaseAPIHandlers(&cfg.SDKConfig, manager)
			runner := NewRunner(base, nil, "", nil, func() *config.Config { return cfg })
			selected, err := runner.findTarget(RunRequest{TargetID: name + "/" + model})
			if err != nil || !selected.DisabledProvider || selected.Source != source || selected.Kind != "openai-compatibility" {
				t.Fatalf("selected target: disabled = %t, source = %q, kind = %q, err = %v", selected.DisabledProvider, selected.Source, selected.Kind, err)
			}
			manual, err := runner.findTarget(RunRequest{AuthID: selected.AuthID, Model: model})
			if err != nil || !manual.DisabledProvider || manual.ID != selected.ID {
				t.Fatalf("manual target: disabled = %t, id = %q, err = %v", manual.DisabledProvider, manual.ID, err)
			}
			request := handlers.ModelExecutionRequest{
				Model: model, EntryProtocol: "openai", ExitProtocol: "openai",
				Body: []byte(`{"model":"disabled-provider-upstream-model","messages":[{"role":"user","content":"hello"}],"max_tokens":1}`),
			}
			assertIsolated := func() {
				t.Helper()
				auth, registered := manager.GetByID(selected.AuthID)
				if source == "config" && (registered || !cfg.OpenAICompatibility[0].Disabled) ||
					source == "credential" && (!registered || !auth.Disabled || auth.Status != coreauth.StatusDisabled) {
					t.Fatal("disabled provider's routing state changed")
				}
				if len(registry.GetGlobalRegistry().GetModelsForClient(selected.AuthID)) != 0 {
					t.Fatal("disabled provider was added to the public registry")
				}
				if _, errPublic := base.ExecuteModel(t.Context(), request); errPublic == nil {
					t.Fatal("ordinary model execution was accepted")
				}
			}
			assertIsolated()
			finished := make(chan error, 1)
			go func() {
				body, _, err := runner.executeSample(t.Context(), selected, request)
				if err == nil && ojson.GetBytesNoCopy(body, "id").String() != "probe" {
					err = fmt.Errorf("unexpected probe response: %s", body)
				}
				finished <- err
			}()
			select {
			case <-started:
			case err := <-finished:
				t.Fatalf("detection ended before upstream was reached: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("detection did not reach the upstream")
			}
			assertIsolated()
			releaseUpstream()
			if err := <-finished; err != nil {
				t.Fatal(err)
			}
			assertIsolated()
		})
	}
}

func TestChatStreamReadsCPAChunks(t *testing.T) {
	var answer strings.Builder
	model, id := "", ""
	status := streamStatus{}
	var pending []byte
	for _, chunk := range []string{
		`{"choices":[{"delta":{"content":"1, "}}]}`,
		`data: {"choices":[{"delta":{"content":"2"},"finish_reason":"stop"}]}`,
		`data: {"choices":[],"usage":{"total_tokens":20}}`,
	} {
		consumeStreamChunk(&pending, []byte(chunk), "chat_completions", &answer, &model, &id, &status)
	}
	if !status.completed || answer.String() != "1, 2" || len(pending) != 0 {
		t.Fatalf("status = %+v, text = %q", status, answer.String())
	}
}

func TestResponseCompletionError(t *testing.T) {
	tests := []struct {
		protocol string
		body     string
		want     string
	}{
		{"responses", `{"status":"completed"}`, ""},
		{"chat_completions", `{"choices":[{"finish_reason":"stop"}]}`, ""},
		{"messages", `{"stop_reason":"end_turn"}`, ""},
		{"gemini", `{"candidates":[{"finishReason":"STOP"}]}`, ""},
		{"chat_completions", `{"choices":[{"finish_reason":"length"}]}`, "length"},
	}
	for _, test := range tests {
		if got := responseCompletionError(test.protocol, []byte(test.body)); got != test.want {
			t.Errorf("responseCompletionError(%s) = %q, want %q", test.protocol, got, test.want)
		}
	}
}
