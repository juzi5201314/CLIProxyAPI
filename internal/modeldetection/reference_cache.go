package modeldetection

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	"github.com/MoeForge/moego/json"
	log "github.com/sirupsen/logrus"
)

// Dubias identifies detector revisions by SHA-256, including retrains of the same bank.
func referenceVersion(reader io.Reader) (string, error) {
	var bundle struct {
		Files struct {
			Detector struct {
				SHA256 string `json:"sha256"`
			} `json:"shared_detector.bin"`
		} `json:"files"`
	}
	data, err := io.ReadAll(io.LimitReader(reader, 4<<20))
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(data, &bundle); err != nil {
		return "", err
	}
	if bundle.Files.Detector.SHA256 == "" {
		return "", errors.New("missing detector version")
	}
	return bundle.Files.Detector.SHA256, nil
}

// The SDK cache starts with a little-endian uint32 length and bundle.json.
func cachedVersion(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() {
		if err := f.Close(); err != nil {
			log.WithError(err).Warn("关闭指纹库缓存失败")
		}
	}()
	var size uint32
	if binary.Read(f, binary.LittleEndian, &size) != nil {
		return ""
	}
	version, _ := referenceVersion(io.LimitReader(f, int64(size)))
	return version
}

func (r *ReferenceData) remoteVersion(source string) (string, error) {
	req, err := http.NewRequestWithContext(r.ctx, http.MethodGet, source+"bundle.json", nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			log.WithError(err).Warn("关闭指纹库响应失败")
		}
	}()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New(resp.Status)
	}
	return referenceVersion(resp.Body)
}

func (r *ReferenceData) fetch(current *lmfpd.Detector) (*lmfpd.Detector, error) {
	if current == nil {
		return r.download(r.sources, nil)
	}
	version := cachedVersion(r.path)
	var failures []error
	var downloadFailed bool
	for _, source := range r.sources {
		if err := r.ctx.Err(); err != nil {
			return nil, err
		}
		remote, err := r.remoteVersion(source)
		if err == nil && remote == version {
			// A stale mirror cannot clear a failed update from the primary source.
			if downloadFailed {
				continue
			}
			now := time.Now()
			return current, os.Chtimes(r.path, now, now)
		}
		if err == nil {
			var next *lmfpd.Detector
			next, err = r.download([]string{source}, current)
			if err == nil {
				return next, nil
			}
			downloadFailed = true
		}
		failures = append(failures, fmt.Errorf("%s: %w", source, err))
	}
	return nil, errors.Join(failures...)
}

func (r *ReferenceData) download(sources []string, current *lmfpd.Detector) (*lmfpd.Detector, error) {
	// An empty cache forces a synchronous SDK download. Its cache writes are
	// best effort, so only publish the detector after the rename succeeds.
	dir, err := os.MkdirTemp(filepath.Dir(r.path), ".reference-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			log.WithError(err).Warn("清理指纹库临时目录失败")
		}
	}()
	path := filepath.Join(dir, "data.bin")
	next, err := lmfpd.Load(r.ctx, lmfpd.LoadOptions{Cache: path, Sources: sources})
	if err != nil {
		return nil, err
	}
	built, err := time.Parse(time.RFC3339, next.BuiltAt())
	if err != nil {
		return nil, err
	}
	if current != nil {
		active, _ := time.Parse(time.RFC3339, current.BuiltAt())
		if built.Before(active) {
			return nil, errors.New("reference mirror is older than the active bank")
		}
	}
	if err := os.Rename(path, r.path); err != nil {
		return nil, err
	}
	return next, nil
}
