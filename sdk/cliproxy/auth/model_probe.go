package auth

import (
	"context"
	"net/http"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

// PrepareModelProbe binds an exact upstream model to an active credential for
// an administrative probe. It does not register the model, run the scheduler,
// or report results to the routing cooldown manager.
func (m *Manager) PrepareModelProbe(ctx context.Context, authID, provider string, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (context.Context, ProviderExecutor, *Auth, cliproxyexecutor.Request, error) {
	auth, ok := m.GetByID(authID)
	if !ok || auth == nil || auth.Disabled || auth.Status == StatusDisabled || auth.RequiresSignIn || auth.RoutingProvider() != provider {
		return ctx, nil, nil, req, &Error{Code: "auth_unavailable", Message: "the selected credential is unavailable", HTTPStatus: http.StatusConflict}
	}
	executor := m.executorFor(provider)
	if executor == nil {
		return ctx, nil, nil, req, &Error{Code: "executor_not_found", Message: "executor not registered for provider", HTTPStatus: http.StatusBadRequest}
	}
	executor = executorForAuth(executor, auth)
	ctx = m.newUpstreamAttemptContext(WithFreshRequestContinuitySession(ctx))
	ctx = withUpstreamAttemptProvider(contextWithRequestedModelAlias(ctx, opts, req.Model), provider)
	var err error
	auth, err = m.prepareRequestAuth(ctx, executor, auth)
	if err != nil {
		return ctx, nil, nil, req, err
	}
	if auth == nil || auth.Disabled || auth.Status == StatusDisabled || auth.RequiresSignIn || auth.RoutingProvider() != provider {
		return ctx, nil, nil, req, &Error{Code: "auth_unavailable", Message: "the selected credential is unavailable", HTTPStatus: http.StatusConflict}
	}
	if rt := m.roundTripperFor(auth); rt != nil {
		ctx = context.WithValue(ctx, roundTripperContextKey{}, rt)
		ctx = context.WithValue(ctx, "cliproxy.roundtripper", rt)
	}
	req = attachResolvedExecutionModelInfo(m.loadAPIKeyModelRouting(), req, auth, req.Model, req.Model, false)
	return ctx, executor, auth, req, nil
}
