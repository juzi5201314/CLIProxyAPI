package executor

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
)

func TestUpstreamWebsocketReplayRequiredError(t *testing.T) {
	err := NewUpstreamWebsocketReplayRequiredError()
	if !IsUpstreamWebsocketReplayRequired(err) {
		t.Fatal("replay error was not recognized")
	}
	if !IsUpstreamWebsocketReplayRequired(fmt.Errorf("wrapped: %w", err)) {
		t.Fatal("wrapped replay error was not recognized")
	}
	statusErr, ok := err.(interface{ StatusCode() int })
	if !ok || statusErr.StatusCode() != http.StatusUpgradeRequired {
		t.Fatalf("replay error = %T %v, want status 426", err, err)
	}
	requestErr, ok := err.(RequestScopedError)
	if !ok || !requestErr.IsRequestScoped() {
		t.Fatalf("replay error = %T, want request scoped", err)
	}
}

func TestWebsocketInputLossSignalIsTurnScoped(t *testing.T) {
	var epoch atomic.Uint64
	first := WithWebsocketInputEpoch(t.Context(), &epoch, 0)
	NotifyWebsocketInputLoss(first)
	second := WithWebsocketInputEpoch(t.Context(), &epoch, epoch.Load())
	select {
	case <-WebsocketInputLossSignal(first):
	default:
		t.Fatal("lost notification while delivering the first completion")
	}
	if !WebsocketInputPredatesLoss(first) || WebsocketInputPredatesLoss(second) {
		t.Fatal("only the first input should predate the loss")
	}
	NotifyWebsocketInputLoss(second)
	select {
	case <-WebsocketInputLossSignal(first):
		t.Fatal("the next turn woke the previous waiter")
	default:
	}
}
