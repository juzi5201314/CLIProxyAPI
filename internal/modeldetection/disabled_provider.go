package modeldetection

import (
	"context"
	"errors"
	"strconv"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func (r *Runner) prepareDisabledProvider(ctx context.Context, target Target) (context.Context, coreauth.ProviderExecutor, *coreauth.Auth, error) {
	auth := target.probeAuth.Clone()
	exec, err := r.disabledProviderExecutor(target)
	if err != nil {
		return ctx, nil, nil, err
	}
	if auth.AuthKind() == coreauth.AuthKindAPIKey {
		if scoped, ok := exec.(coreauth.APIKeyConfigExecutor); ok {
			exec = scoped.ForAPIKey()
		}
	}
	ctx = coreauth.WithFreshRequestContinuitySession(ctx)
	if preparer, ok := exec.(coreauth.RequestAuthPreparer); ok && preparer.ShouldPrepareRequestAuth(auth) {
		auth, err = preparer.PrepareRequestAuth(ctx, auth)
		if err != nil {
			return ctx, nil, nil, err
		}
	}
	return ctx, exec, auth, nil
}

func (r *Runner) disabledProviderExecutor(target Target) (coreauth.ProviderExecutor, error) {
	cfg := target.probeConfig
	switch target.Kind {
	case "openai-compatibility":
		if target.Source == "config" {
			index, err := strconv.Atoi(target.probeAuth.Attributes[coreauth.AttributeConfigIndex])
			if err != nil || index < 0 || index >= len(cfg.OpenAICompatibility) {
				return nil, ErrTargetUnavailable
			}
			return executor.NewOpenAICompatProbeExecutor(target.Provider, cfg, &cfg.OpenAICompatibility[index]), nil
		}
		return executor.NewOpenAICompatExecutor(target.Provider, cfg), nil
	case "codex":
		return executor.NewCodexAutoExecutor(cfg), nil
	case "claude":
		return executor.NewClaudeExecutor(cfg), nil
	case "gemini":
		return executor.NewGeminiExecutor(cfg), nil
	case "interactions":
		return executor.NewGeminiInteractionsExecutor(cfg), nil
	case "vertex":
		return executor.NewGeminiVertexExecutor(cfg), nil
	case "xai":
		return executor.NewXAIAutoExecutor(cfg), nil
	case "meta":
		return executor.NewMetaExecutor(cfg), nil
	case "antigravity":
		return executor.NewAntigravityExecutor(cfg), nil
	case "kimi", "kimi-ai", "kimi.ai", "kimi.com":
		return executor.NewKimiExecutor(cfg), nil
	case "devin":
		return executor.NewDevinExecutor(cfg), nil
	default:
		if exec, ok := r.executor.AuthManager.Executor(target.Provider); ok {
			return exec, nil
		}
		return nil, errors.New("no executor is available for the selected disabled provider")
	}
}
