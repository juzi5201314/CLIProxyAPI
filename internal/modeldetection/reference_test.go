package modeldetection

import (
	"context"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/klauspost/compress/zstd"
)

func TestReferenceRefresh(t *testing.T) {
	// A minimal Dubias bank with no model rows exercises the real SDK cache codec.
	var version, downloads atomic.Int32
	version.Store(1)
	started, release := make(chan struct{}), make(chan struct{})
	resume := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := version.Load()
		if v == 4 && r.URL.Path == "/mirror/bundle.json" {
			v = 2
		}
		if v == 0 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		built := fmt.Sprintf("2026-01-%02dT00:00:00Z", v)
		if r.URL.Path == "/bundle.json" || r.URL.Path == "/mirror/bundle.json" {
			fmt.Fprintf(w, `{"schema":"lmfpd-data-v1","detector_schema":"shared-detector-v2","built_at":%q,"models":[],"files":{"shared_detector.bin":{"parts":["part"],"sha256":"%064d"}}}`, built, v)
			return
		}
		if v == 4 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		downloads.Add(1)
		if v == 2 {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		if v == 3 {
			select {
			case <-resume:
			case <-r.Context().Done():
				return
			}
		}
		header := fmt.Sprintf(`{"schema":"shared-detector-v2","bank_built_at":%q}`, built)
		data := make([]byte, (4+len(header)+3)&^3)
		binary.LittleEndian.PutUint32(data, uint32(len(header)))
		copy(data[4:], header)
		enc, err := zstd.NewWriter(nil)
		if err != nil {
			t.Error(err)
			return
		}
		w.Write(enc.EncodeAll(data, nil))
		enc.Close()
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "reference-data.bin")
	sources := []string{server.URL + "/", server.URL + "/mirror/"}
	ref := newReferenceData(path, sources)
	defer ref.Close()
	ctx := t.Context()
	first, err := ref.getDetector(ctx)
	if err != nil || first.BuiltAt() != "2026-01-01T00:00:00Z" {
		t.Fatalf("initial load: %v", err)
	}
	if updated, err := ref.Refresh(ctx); err != nil || updated || downloads.Load() != 1 {
		t.Fatalf("unchanged: updated=%v err=%v downloads=%d", updated, err, downloads.Load())
	}
	version.Store(2)
	done := make(chan error, 1)
	go func() { _, err := ref.Refresh(ctx); done <- err }()
	<-started
	if got, err := ref.getDetector(ctx); err != nil || got != first || !ref.Status().Checking {
		t.Fatal("refresh blocked or replaced the active detector too early")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := ref.Refresh(canceled); err != context.Canceled {
		t.Fatalf("joining a refresh: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	second, err := ref.getDetector(ctx)
	if err != nil || second.BuiltAt() != "2026-01-02T00:00:00Z" || first == second || downloads.Load() != 2 {
		t.Fatalf("hot swap: %v", err)
	}
	version.Store(4)
	if _, err := ref.Refresh(ctx); err == nil {
		t.Fatal("an outdated mirror hid a failed download")
	}
	version.Store(0)
	if _, err := ref.Refresh(ctx); err == nil || !ref.Status().Failed {
		t.Fatal("failed update was not reported")
	}
	if got, err := ref.getDetector(ctx); err != nil || got != second {
		t.Fatal("failed update replaced active detector")
	}
	ref.Close()
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	version.Store(3)
	restarted := newReferenceData(path, sources)
	defer restarted.Close()
	if got, err := restarted.getDetector(ctx); err != nil || got.BuiltAt() != second.BuiltAt() {
		t.Fatal("failed update replaced disk cache")
	}
	restarted.mu.Lock()
	check := restarted.pending
	restarted.mu.Unlock()
	if check == nil {
		t.Fatal("stale cache did not trigger a background check")
	}
	close(resume)
	<-check.done
	if status := restarted.Status(); status.BuiltAt != "2026-01-03T00:00:00Z" || status.CheckedAt.IsZero() {
		t.Fatalf("automatic update: %+v", status)
	}
}

func TestReferenceSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// A missing local bank fails without network I/O, so retries use only virtual time.
		dir := t.TempDir()
		ref := newReferenceData(filepath.Join(dir, "cache"), []string{dir})
		if _, err := ref.Refresh(t.Context()); err == nil {
			t.Fatal("expected missing bank")
		}
		for range 2 {
			last := ref.Status().CheckedAt
			<-time.After(24*time.Hour - time.Second)
			synctest.Wait()
			if !ref.Status().CheckedAt.Equal(last) {
				t.Fatal("checked too soon")
			}
			<-time.After(time.Second)
			synctest.Wait()
			if !ref.Status().CheckedAt.Equal(last.Add(24 * time.Hour)) {
				t.Fatal("missed daily check")
			}
		}
		ref.Close()
		last := ref.Status().CheckedAt
		<-time.After(24 * time.Hour)
		synctest.Wait()
		if !ref.Status().CheckedAt.Equal(last) {
			t.Fatal("checked after close")
		}
	})
}
