package auth

import (
	"context"
	"testing"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executionregistry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

type retryProxyExecutor struct{ homeExecutionExecutor }

func (e *retryProxyExecutor) Execute(ctx context.Context, auth *Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	if auth.ID == "first" {
		return cliproxyexecutor.Response{}, errSelectedAuthCallbackFailure
	}
	return e.homeExecutionExecutor.Execute(ctx, auth, req, opts)
}

func TestHomeResponseProxyUsesSuccessfulCredential(t *testing.T) {
	for _, tc := range []struct{ name, override, want string }{
		{"credential", "", "direct"},
		{"request override", "http://request.test:8080", "http://request.test:8080"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager := NewManager(nil, nil, nil)
			manager.SetConfig(&internalconfig.Config{Home: internalconfig.HomeConfig{Enabled: true}})
			dispatch := &accountedHomeExecutionDispatcher{auths: []Auth{
				{ID: "first", Provider: "home-execution", Status: StatusActive, ProxyURL: "http://first.test:8080"},
				{ID: "second", Provider: "home-execution", Status: StatusActive, ProxyURL: "direct"},
			}}
			manager.PublishHomeDispatch(dispatch, executionregistry.New(), 1)
			manager.RegisterExecutor(&retryProxyExecutor{})
			var received []string
			ctx := WithResponseProxyCallback(t.Context(), func(raw string) { received = append(received, raw) })
			_, err := manager.Execute(ctx, []string{"home-execution"}, cliproxyexecutor.Request{Model: "image"}, cliproxyexecutor.Options{ProxyURL: tc.override})
			if err != nil {
				t.Fatal(err)
			}
			if dispatch.calls.Load() != 2 || len(received) != 1 || received[0] != tc.want {
				t.Fatalf("dispatches = %d, notifications = %d; expected only the successful proxy policy", dispatch.calls.Load(), len(received))
			}
		})
	}
}
