package modeldetection

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/interfaces"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/watcher/synthesizer"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

type Runner struct {
	executor      *handlers.BaseAPIHandler
	store         *Store
	dataPath      string
	loadMu        sync.Mutex
	detector      *lmfpd.Detector
	cachedModels  func(*coreauth.Auth) []*registry.ModelInfo
	currentConfig func() *config.Config
}

func NewRunner(executor *handlers.BaseAPIHandler, store *Store, dataPath string, cachedModels func(*coreauth.Auth) []*registry.ModelInfo, currentConfig func() *config.Config) *Runner {
	return &Runner{executor: executor, store: store, dataPath: dataPath, cachedModels: cachedModels, currentConfig: currentConfig}
}

func (r *Runner) Targets() ([]Target, []Credential, error) {
	targets := make([]Target, 0)
	credentials := make([]Credential, 0)
	if r == nil || r.executor == nil || r.executor.AuthManager == nil {
		return targets, credentials, nil
	}
	manager := r.executor.AuthManager
	home := manager.HomeEnabled()
	var cfg *config.Config
	var configuredModels map[string][]string
	auths := manager.List()
	if !home && r.currentConfig != nil {
		cfg = r.currentConfig()
		detached, models, err := synthesizer.DisabledModelProbeCredentials(cfg)
		if err != nil {
			return nil, nil, err
		}
		configuredModels = models
		auths = append(auths, detached...)
	}
	for _, auth := range auths {
		if auth == nil || auth.ID == "" || strings.EqualFold(auth.StatusMessage, "removed via management api") {
			continue
		}
		base := detectionTarget(auth, "")
		if base.DisabledProvider {
			_, detached := configuredModels[auth.ID]
			if home || (auth.AuthSourceKind() == coreauth.AuthSourceConfig && !detached) {
				continue
			}
			base.probeAuth = auth
			base.probeConfig = cfg
		}
		if !auth.RequiresSignIn {
			credentials = append(credentials, Credential{AuthID: auth.ID, Name: base.Name, Protocol: base.Protocol,
				Source: base.Source, Kind: base.Kind, DisabledProvider: base.DisabledProvider})
		}
		seen := make(map[string]struct{})
		addModel := func(model string, unpublished bool) {
			model = strings.TrimSpace(model)
			if model == "" {
				return
			}
			key := strings.ToLower(model)
			if _, exists := seen[key]; exists {
				return
			}
			seen[key] = struct{}{}
			target := base
			target.Model = model
			target.ID = target.Name + "/" + model
			target.Unpublished = unpublished
			targets = append(targets, target)
		}
		if !base.DisabledProvider {
			for _, model := range registry.GetGlobalRegistry().GetModelsForClient(auth.ID) {
				addModel(model.ID, false)
			}
		}
		if home || auth.RequiresSignIn {
			continue
		}
		configured, detached := configuredModels[auth.ID]
		if !detached {
			configured = manager.ConfiguredUpstreamModels(auth)
		}
		for _, model := range configured {
			addModel(model, true)
		}
		if r.cachedModels != nil {
			for _, model := range r.cachedModels(auth) {
				addModel(model.ID, true)
			}
		}
		if len(configured) == 0 && auth.Attributes["compat_name"] == "" {
			for _, model := range registry.GetStaticModelDefinitionsByChannel(auth.Provider) {
				addModel(model.ID, true)
			}
		}
		for model := range strings.SplitSeq(auth.Attributes["excluded_models"], ",") {
			if !strings.Contains(model, "*") {
				addModel(model, true)
			}
		}
	}
	ids := make(map[string]int, len(targets))
	for _, target := range targets {
		ids[target.ID]++
	}
	for index := range targets {
		if ids[targets[index].ID] > 1 {
			target := &targets[index]
			target.Name += " (" + target.AuthID + ")"
			target.ID = target.Name + "/" + target.Model
		}
	}
	sortTargets(targets)
	sort.Slice(credentials, func(i, j int) bool {
		if credentials[i].Name == credentials[j].Name {
			return credentials[i].AuthID < credentials[j].AuthID
		}
		return credentials[i].Name < credentials[j].Name
	})
	if home {
		credentials = credentials[:0]
	}
	return targets, credentials, nil
}

func detectionTarget(auth *coreauth.Auth, model string) Target {
	provider := auth.RoutingProvider()
	name := strings.TrimSpace(auth.Label)
	if name == "" {
		name = provider
	}
	protocol := inferProtocol(provider)
	kind := strings.ToLower(strings.TrimSpace(auth.Provider))
	if auth.Attributes["compat_name"] != "" || kind == "openai-compatibility" {
		kind = "openai-compatibility"
		protocol = "chat_completions"
	}
	if kind == "gemini-interactions" {
		kind = "interactions"
	}
	source := "credential"
	if auth.AuthSourceKind() == coreauth.AuthSourceConfig {
		source = "config"
	}
	return Target{ID: name + "/" + model, AuthID: auth.ID, Provider: provider, Name: name, Model: model, Protocol: protocol,
		DisabledProvider: auth.Disabled || auth.Status == coreauth.StatusDisabled, Source: source, Kind: kind}
}

func (r *Runner) Run(ctx context.Context, request RunRequest, onProgress func(Progress)) (Record, error) {
	if r == nil || r.executor == nil || r.store == nil {
		return Record{}, errors.New("model detection is unavailable")
	}
	target, err := r.findTarget(request)
	if err != nil {
		return Record{}, err
	}
	options, protocolID, err := normalizeRequest(request, target.Protocol)
	if err != nil {
		return Record{}, err
	}
	challenges, err := lmfpd.GenerateChallenges(options.Count)
	if err != nil {
		return Record{}, err
	}
	recordID, err := newID()
	if err != nil {
		return Record{}, fmt.Errorf("create result id: %w", err)
	}
	record := Record{
		ID:         recordID,
		CreatedAt:  time.Now().UTC(),
		Target:     target,
		Options:    options,
		Challenges: challenges,
		Samples:    make([]lmfpd.Sample, len(challenges)),
	}
	emit := func(event Progress) {
		if onProgress != nil {
			onProgress(event)
		}
	}
	for index, challenge := range challenges {
		emit(Progress{Phase: "queued", Index: index, ExpectedCount: challenge.ExpectedCount})
	}
	detector, err := r.getDetector(ctx)
	if err != nil {
		record.Error = "加载检测参考数据失败: " + err.Error()
		for index := range record.Samples {
			record.Samples[index] = lmfpd.Sample{
				State:         "failed",
				ExpectedCount: challenges[index].ExpectedCount,
				Error:         stringPointer(record.Error),
			}
			emit(Progress{Phase: "failed", Index: index, ExpectedCount: challenges[index].ExpectedCount})
		}
		if saveErr := r.store.Save(context.WithoutCancel(ctx), record); saveErr != nil {
			return Record{}, saveErr
		}
		return record, nil
	}

	jobs := make(chan int, len(challenges))
	for index := range challenges {
		jobs <- index
	}
	close(jobs)
	var workers sync.WaitGroup
	for range options.Parallel {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for index := range jobs {
				challenge := challenges[index]
				report := func(phase string, count int) {
					emit(Progress{Phase: phase, Index: index, Count: count, ExpectedCount: challenge.ExpectedCount})
				}
				report("waiting", 0)
				sample := r.requestSample(ctx, target, challenge, protocolID, options, report)
				record.Samples[index] = sample
				report(sample.State, sample.Count)
			}
		}()
	}
	workers.Wait()

	outputs := make([]lmfpd.Output, len(record.Samples))
	accepted := 0
	for index, sample := range record.Samples {
		outputs[index].ExpectedCount = sample.ExpectedCount
		if sample.State == "complete" {
			outputs[index].Text = sample.Text
			accepted++
		}
	}
	if accepted > 0 {
		emit(Progress{Phase: "analyzing"})
		record.Analysis, err = detector.Analyze(outputs, false)
		if err != nil {
			record.Error = "检测结果评分失败: " + err.Error()
		} else if len(record.Analysis.Results) == 0 {
			record.Error = record.Analysis.Evidence.Reason
		}
	} else {
		record.Error = "没有可评分的有效回答。"
	}
	if err := r.store.Save(context.WithoutCancel(ctx), record); err != nil {
		return Record{}, err
	}
	return record, nil
}

func (r *Runner) findTarget(request RunRequest) (Target, error) {
	if request.TargetID == "" {
		model := strings.TrimSpace(request.Model)
		manager := r.executor.AuthManager
		if model == "" || manager == nil || manager.HomeEnabled() {
			return Target{}, ErrTargetUnavailable
		}
		auth, found := manager.GetByID(request.AuthID)
		var cfg *config.Config
		if r.currentConfig != nil {
			cfg = r.currentConfig()
		}
		if strings.HasPrefix(request.AuthID, "probe:") {
			detached, _, err := synthesizer.DisabledModelProbeCredentials(cfg)
			if err != nil {
				return Target{}, err
			}
			for _, candidate := range detached {
				if candidate.ID == request.AuthID {
					auth, found = candidate, true
					break
				}
			}
		}
		if !found || auth == nil || auth.RequiresSignIn || strings.EqualFold(auth.StatusMessage, "removed via management api") {
			return Target{}, ErrTargetUnavailable
		}
		target := detectionTarget(auth, model)
		target.Unpublished = true
		if target.DisabledProvider {
			if target.Source == "config" && !strings.HasPrefix(auth.ID, "probe:") {
				return Target{}, ErrTargetUnavailable
			}
			target.probeAuth, target.probeConfig = auth, cfg
		}
		return target, nil
	}
	targets, _, err := r.Targets()
	if err != nil {
		return Target{}, err
	}
	for _, target := range targets {
		if target.ID == request.TargetID {
			return target, nil
		}
	}
	return Target{}, ErrTargetUnavailable
}

func (r *Runner) getDetector(ctx context.Context) (*lmfpd.Detector, error) {
	r.loadMu.Lock()
	defer r.loadMu.Unlock()
	if r.detector != nil {
		return r.detector, nil
	}
	detector, err := lmfpd.Load(ctx, lmfpd.LoadOptions{Cache: r.dataPath})
	if err == nil {
		r.detector = detector
	}
	return detector, err
}

func (r *Runner) requestSample(ctx context.Context, target Target, challenge lmfpd.Challenge, protocolID string, options Options, report func(string, int)) lmfpd.Sample {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sample := lmfpd.Sample{State: "waiting", ExpectedCount: challenge.ExpectedCount}
	if ctx.Err() != nil {
		sample.State = "cancelled"
		sample.Error = stringPointer(ctx.Err().Error())
		return sample
	}
	entryProtocol, err := entryProtocol(protocolID)
	if err != nil {
		sample.State = "failed"
		sample.Error = stringPointer(err.Error())
		return sample
	}
	body, err := buildRequestBody(protocolID, target.Model, challenge.Prompt, options.Stream, options.Effort)
	if err != nil {
		sample.State = "failed"
		sample.Error = stringPointer(err.Error())
		return sample
	}
	request := handlers.ModelExecutionRequest{
		EntryProtocol:   entryProtocol,
		ExitProtocol:    entryProtocol,
		Model:           target.Model,
		Stream:          options.Stream,
		Body:            body,
		ForcedProvider:  target.Provider,
		SkipModelRouter: true,
		AuthID:          target.AuthID,
		CallerScope:     "model-detection",
	}
	started := time.Now()
	payload, chunks, err := r.executeSample(ctx, target, request)
	if err != nil {
		sample.State = "failed"
		sample.Error = stringPointer(coreauth.SanitizeUpstreamErrorSummary(err.Error()))
		return sample
	}
	var answer strings.Builder
	var responseID, responseModel string
	status := streamStatus{}
	if options.Stream {
		var pending []byte
		var lastReport time.Time
		reportedBytes := -1
		for chunk, streamErr := range chunks {
			if streamErr != nil {
				sample.State = "failed"
				sample.Error = stringPointer(coreauth.SanitizeUpstreamErrorSummary(streamErr.Error()))
				break
			}
			if len(chunk) == 0 {
				continue
			}
			if sample.FirstByteMs == nil {
				elapsed := time.Since(started).Milliseconds()
				sample.FirstByteMs = &elapsed
			}
			consumeStreamChunk(&pending, chunk, protocolID, &answer, &responseModel, &responseID, &status)
			if report != nil && answer.Len() != reportedBytes && time.Since(lastReport) >= 200*time.Millisecond {
				report("streaming", len(lmfpd.ParseNumbers(answer.String())))
				lastReport = time.Now()
				reportedBytes = answer.Len()
			}
		}
		if len(pending) > 0 {
			consumeStreamFrame(pending, protocolID, &answer, &responseModel, &responseID, &status)
		}
	} else {
		elapsed := time.Since(started).Milliseconds()
		sample.FirstByteMs = &elapsed
		answerText, model, id := responseText(protocolID, payload)
		answer.WriteString(answerText)
		responseModel, responseID = model, id
		status.error = responseCompletionError(protocolID, payload)
		status.completed = status.error == ""
	}

	text := answer.String()
	sample.RawText = text
	sample.Text = text
	sample.Count = len(lmfpd.ParseNumbers(text))
	if responseID != "" {
		sample.ResponseID = &responseID
	}
	if responseModel != "" {
		sample.ResponseModel = &responseModel
	}
	if err := ctx.Err(); err != nil {
		sample.State = "cancelled"
		sample.Error = stringPointer(err.Error())
		return sample
	}
	if sample.State != "failed" && (!status.completed || status.error != "") {
		sample.State = "failed"
		if status.error == "" {
			status.error = finishError(status.finish)
		}
		sample.Error = stringPointer("回复未正常结束 (" + status.error + ")。")
	}
	if sample.State != "failed" {
		minimum := max(80, (challenge.ExpectedCount*55+99)/100)
		if sample.Count >= minimum {
			sample.State = "complete"
		} else {
			sample.State = "failed"
			sample.Error = stringPointer("回答中的有效整数不足。")
		}
	}
	return sample
}

func (r *Runner) executeSample(ctx context.Context, target Target, request handlers.ModelExecutionRequest) ([]byte, iter.Seq2[[]byte, error], error) {
	if target.Unpublished {
		manager := r.executor.AuthManager
		if manager.HomeEnabled() {
			return nil, nil, ErrTargetUnavailable
		}
		opts := coreexecutor.Options{
			Stream: request.Stream, SourceFormat: translator.FromString(request.EntryProtocol),
			ResponseFormat: translator.FromString(request.ExitProtocol), OriginalRequest: request.Body,
		}
		req := coreexecutor.Request{Model: request.Model, Payload: request.Body}
		var execCtx context.Context
		var executor coreauth.ProviderExecutor
		var auth *coreauth.Auth
		var err error
		if target.DisabledProvider {
			execCtx, executor, auth, err = r.prepareDisabledProvider(ctx, target)
		} else {
			execCtx, executor, auth, req, err = manager.PrepareModelProbe(ctx, target.AuthID, target.Provider, req, opts)
		}
		if err != nil {
			return nil, nil, err
		}
		if !request.Stream {
			result, err := executor.Execute(execCtx, auth, req, opts)
			return result.Payload, nil, err
		}
		result, err := executor.ExecuteStream(execCtx, auth, req, opts)
		if err != nil {
			return nil, nil, err
		}
		return nil, func(yield func([]byte, error) bool) {
			for chunk := range result.Chunks {
				if !yield(chunk.Payload, chunk.Err) {
					return
				}
			}
		}, nil
	}
	if !request.Stream {
		result, err := r.executor.ExecuteModel(ctx, request)
		if err != nil {
			return nil, nil, errors.New(modelExecutionError(err))
		}
		return result.Body, nil, nil
	}
	result, err := r.executor.ExecuteModelStream(ctx, request)
	if err != nil {
		return nil, nil, errors.New(modelExecutionError(err))
	}
	return nil, func(yield func([]byte, error) bool) {
		for chunk := range result.Chunks {
			if chunk.Err != nil {
				yield(chunk.Payload, chunk.Err)
				return
			}
			if !yield(chunk.Payload, nil) {
				return
			}
		}
	}, nil
}

func normalizeRequest(request RunRequest, inferredProtocol string) (Options, string, error) {
	if request.Count == 0 {
		request.Count = 3
	}
	if request.Count < 1 || request.Count > 3 {
		return Options{}, "", invalidRequest("检测数量必须为 1 到 3")
	}
	if request.Parallel == 0 {
		request.Parallel = min(3, request.Count)
	}
	if request.Parallel < 1 || request.Parallel > request.Count {
		return Options{}, "", invalidRequest("并发数必须为 1 到检测数量")
	}
	mode := strings.TrimSpace(request.Protocol)
	if mode == "" {
		mode = "auto"
	}
	protocolID := mode
	if mode == "auto" {
		protocolID = inferredProtocol
	}
	switch protocolID {
	case "responses", "chat_completions", "messages", "gemini":
	default:
		return Options{}, "", invalidRequest("接口协议无效")
	}
	effort := strings.TrimSpace(request.Effort)
	if effort == "" {
		effort = "off"
	}
	switch effort {
	case "off", "minimal", "low", "medium", "high", "xhigh":
	default:
		return Options{}, "", invalidRequest("思考等级无效")
	}
	return Options{
		Protocol:     protocolID,
		ProtocolMode: mode,
		Count:        request.Count,
		Parallel:     request.Parallel,
		Stream:       request.Stream,
		Effort:       effort,
	}, protocolID, nil
}

func inferProtocol(provider string) string {
	provider = strings.ToLower(provider)
	switch {
	case strings.Contains(provider, "claude"), strings.Contains(provider, "anthropic"):
		return "messages"
	case strings.Contains(provider, "codex"), strings.Contains(provider, "chatgpt"):
		return "responses"
	case strings.Contains(provider, "gemini"), strings.Contains(provider, "google"), strings.Contains(provider, "vertex"), strings.Contains(provider, "antigravity"), strings.Contains(provider, "aistudio"):
		return "gemini"
	default:
		return "chat_completions"
	}
}

func entryProtocol(protocolID string) (string, error) {
	switch protocolID {
	case "responses":
		return "openai-response", nil
	case "chat_completions":
		return "openai", nil
	case "messages":
		return "claude", nil
	case "gemini":
		return "gemini", nil
	default:
		return "", errors.New("unsupported API protocol")
	}
}

func buildRequestBody(protocolID, model, prompt string, stream bool, effort string) ([]byte, error) {
	var body string
	switch protocolID {
	case "responses":
		body = `{"model":"","input":[{"role":"user","content":""}],"stream":false}`
	case "chat_completions":
		body = `{"model":"","messages":[{"role":"user","content":""}],"stream":false}`
	case "messages":
		body = `{"model":"","messages":[{"role":"user","content":""}],"max_tokens":8192,"stream":false}`
	case "gemini":
		body = `{"contents":[{"role":"user","parts":[{"text":""}]}]}`
	default:
		return nil, errors.New("unsupported API protocol")
	}
	doc := ojson.NewDocString(body)
	if err := doc.Set("model", model); err != nil {
		return nil, fmt.Errorf("set request model: %w", err)
	}
	var promptPath string
	switch protocolID {
	case "responses":
		promptPath = "input.0.content"
	case "chat_completions", "messages":
		promptPath = "messages.0.content"
	case "gemini":
		promptPath = "contents.0.parts.0.text"
	}
	if err := doc.Set(promptPath, prompt); err != nil {
		return nil, fmt.Errorf("set request challenge: %w", err)
	}
	if protocolID != "gemini" {
		if err := doc.Set("stream", stream); err != nil {
			return nil, fmt.Errorf("set request streaming mode: %w", err)
		}
	}
	if effort != "off" {
		var path string
		switch protocolID {
		case "responses":
			path = "reasoning.effort"
		case "chat_completions":
			path = "reasoning_effort"
		case "messages":
			if err := doc.Set("thinking.type", "adaptive"); err != nil {
				return nil, fmt.Errorf("set Claude thinking mode: %w", err)
			}
			if err := doc.Set("output_config.effort", effort); err != nil {
				return nil, fmt.Errorf("set Claude thinking effort: %w", err)
			}
		case "gemini":
			path = "generationConfig.thinkingConfig.thinkingLevel"
		}
		if path != "" {
			if err := doc.Set(path, effort); err != nil {
				return nil, fmt.Errorf("set request reasoning effort: %w", err)
			}
		}
	}
	return doc.Bytes(), nil
}

func sortTargets(targets []Target) {
	sort.Slice(targets, func(i, j int) bool {
		left := strings.ToLower(targets[i].Name + "/" + targets[i].Model + "/" + targets[i].AuthID)
		right := strings.ToLower(targets[j].Name + "/" + targets[j].Model + "/" + targets[j].AuthID)
		return left < right
	})
}

func newID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func stringPointer(value string) *string {
	return &value
}

func modelExecutionError(err *interfaces.ErrorMessage) string {
	if err.Error != nil {
		return coreauth.SanitizeUpstreamErrorSummary(err.Error.Error())
	}
	if message := http.StatusText(err.StatusCode); message != "" {
		return message
	}
	return "model request failed"
}
