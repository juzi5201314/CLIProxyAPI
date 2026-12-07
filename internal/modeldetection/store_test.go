package modeldetection

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	lmfpd "github.com/Ikaleio/dubias/sdk/go"
)

func TestStoreSaveListAndGet(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "model-detection", "records.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})

	probability := 0.875
	record := Record{
		ID:        "run-1",
		CreatedAt: time.Date(2026, time.December, 7, 4, 30, 0, 0, time.UTC),
		Target:    Target{ID: "openai/model-a", AuthID: "auth-1", Provider: "openai", Name: "OpenAI", Model: "model-a"},
		Options:   Options{Protocol: "chat_completions", Count: 1, Parallel: 1},
		Challenges: []lmfpd.Challenge{
			{ID: "challenge-1", Prompt: "return 1", ExpectedCount: 292},
		},
		Samples: []lmfpd.Sample{
			{State: "complete", Text: "1", RawText: "1", ExpectedCount: 292, Count: 1},
		},
		Analysis: &lmfpd.Analysis{
			Decision: "partial", Prediction: "model-a", PredictionName: "Model A", Probability: &probability,
		},
	}
	if err := store.Save(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Get(context.Background(), record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Analysis == nil || loaded.Analysis.PredictionName != "Model A" || loaded.Samples[0].RawText != "1" {
		t.Fatalf("loaded record did not preserve result details: %+v", loaded)
	}
	runs, err := store.List(context.Background(), 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != record.ID || runs[0].Probability == nil || *runs[0].Probability != probability {
		t.Fatalf("listed runs = %+v", runs)
	}
}
