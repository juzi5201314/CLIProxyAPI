package modeldetection

import (
	"context"
	"os"
	"sync"
	"time"

	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	log "github.com/sirupsen/logrus"
)

const referenceInterval = 24 * time.Hour

type ReferenceStatus struct {
	BuiltAt   string    `json:"built_at,omitempty"`
	CheckedAt time.Time `json:"checked_at,omitzero"`
	Checking  bool      `json:"checking"`
	Failed    bool      `json:"failed"`
}

type referenceCheck struct {
	done    chan struct{}
	updated bool
	err     error
}

type ReferenceData struct {
	path     string
	sources  []string
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	detector *lmfpd.Detector
	status   ReferenceStatus
	pending  *referenceCheck
	timer    *time.Timer
}

func newReferenceData(path string, sources []string) *ReferenceData {
	ctx, cancel := context.WithCancel(context.Background())
	r := &ReferenceData{path: path, sources: sources, ctx: ctx, cancel: cancel}
	info, err := os.Stat(path)
	if err != nil {
		return r
	}
	// Load only the local cache. An expired cache must not start the SDK's
	// detached refresh, and a corrupt one must not trigger a blocking download.
	local, stop := context.WithCancel(ctx)
	stop()
	d, err := lmfpd.Load(local, lmfpd.LoadOptions{Cache: path, TTL: time.Duration(1<<63 - 1), Sources: sources})
	if err != nil {
		return r
	}
	r.detector = d
	r.status = ReferenceStatus{BuiltAt: d.BuiltAt(), CheckedAt: info.ModTime().UTC()}
	r.mu.Lock()
	if delay := referenceInterval - time.Since(info.ModTime()); delay > 0 {
		r.scheduleLocked(delay)
	} else {
		r.startLocked()
	}
	r.mu.Unlock()
	return r
}

func (r *ReferenceData) Close() {
	r.mu.Lock()
	r.cancel()
	if r.timer != nil {
		r.timer.Stop()
	}
	pending := r.pending
	r.mu.Unlock()
	if pending != nil {
		<-pending.done
	}
}

func (r *ReferenceData) Status() ReferenceStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status
}

func (r *ReferenceData) getDetector(ctx context.Context) (*lmfpd.Detector, error) {
	r.mu.Lock()
	d := r.detector
	if d != nil {
		r.mu.Unlock()
		return d, nil
	}
	check := r.startLocked()
	r.mu.Unlock()
	if _, err := check.wait(ctx); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.detector, nil
}

func (r *ReferenceData) Refresh(ctx context.Context) (bool, error) {
	r.mu.Lock()
	check := r.startLocked()
	r.mu.Unlock()
	return check.wait(ctx)
}

func (c *referenceCheck) wait(ctx context.Context) (bool, error) {
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-c.done:
		return c.updated, c.err
	}
}

func (r *ReferenceData) scheduleLocked(delay time.Duration) {
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.ctx.Err() == nil && r.timer == timer {
			r.startLocked()
		}
	})
	r.timer = timer
}

func (r *ReferenceData) startLocked() *referenceCheck {
	if r.pending != nil {
		return r.pending
	}
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	check := &referenceCheck{done: make(chan struct{})}
	if err := r.ctx.Err(); err != nil {
		check.err = err
		close(check.done)
		return check
	}
	r.pending = check
	r.status.Checking = true
	go r.update(check, r.detector)
	return check
}

func (r *ReferenceData) update(check *referenceCheck, current *lmfpd.Detector) {
	next, err := r.fetch(current)
	r.mu.Lock()
	defer r.mu.Unlock()
	check.err = err
	r.pending = nil
	r.status.Checking = false
	r.status.Failed = err != nil
	r.status.CheckedAt = time.Now().UTC()
	if err == nil {
		check.updated = next != current
		r.detector = next
		r.status.BuiltAt = next.BuiltAt()
	} else if r.ctx.Err() == nil {
		log.WithError(err).Warn("模型检测指纹库更新失败")
	}
	if r.ctx.Err() == nil {
		r.scheduleLocked(referenceInterval)
	}
	close(check.done)
}
