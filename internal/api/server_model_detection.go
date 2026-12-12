package api

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/MoeForge/moego/json"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/modeldetection"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
)

func (s *Server) modelDetection() (*modeldetection.Runner, error) {
	s.modelDetectionMu.Lock()
	defer s.modelDetectionMu.Unlock()
	if s.modelDetectionClosing || s.handlers == nil {
		return nil, errors.New("model detection is unavailable")
	}
	if s.modelDetectionRunner != nil {
		return s.modelDetectionRunner, nil
	}
	authDir, err := util.ResolveAuthDir(s.getConfig().AuthDir)
	if err != nil {
		return nil, err
	}
	dataDir, err := filepath.Abs(filepath.Join(authDir, "model-detection"))
	if err != nil {
		return nil, err
	}
	store, err := modeldetection.Open(filepath.Join(dataDir, "records.db"))
	if err != nil {
		return nil, err
	}
	s.modelDetectionStore = store
	s.modelDetectionRunner = modeldetection.NewRunner(s.handlers, store, filepath.Join(dataDir, "reference-data.bin"), s.mgmt.CachedCredentialModels, s.getConfig)
	return s.modelDetectionRunner, nil
}

func (s *Server) modelDetectionReference(c *gin.Context) {
	runner, err := s.modelDetection()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
		return
	}
	if c.Request.Method == http.MethodGet {
		c.JSON(http.StatusOK, runner.Status())
		return
	}
	updated, err := runner.Refresh(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "模型检测指纹库更新失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"updated": updated, "reference": runner.Status()})
}

func (s *Server) getModelDetectionTargets(c *gin.Context) {
	runner, err := s.modelDetection()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
		return
	}
	targets, credentials, err := runner.Targets()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"targets": targets, "credentials": credentials})
}

func (s *Server) createModelDetectionRun(c *gin.Context) {
	var request modeldetection.RunRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	runner, err := s.modelDetection()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
		return
	}
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()
	var progress func(modeldetection.Progress)
	streaming := c.GetHeader("Accept") == "text/event-stream"
	if streaming {
		var mu sync.Mutex
		progress = func(update modeldetection.Progress) {
			mu.Lock()
			defer mu.Unlock()
			if ctx.Err() != nil {
				return
			}
			if !c.Writer.Written() {
				c.Header("Content-Type", "text/event-stream")
				c.Header("Cache-Control", "no-store")
				c.Header("X-Accel-Buffering", "no")
			}
			if err := writeDetectionEvent(c.Writer, "progress", update); err != nil {
				cancel()
			}
		}
	}
	record, err := runner.Run(ctx, request, progress)
	if streaming && c.Writer.Written() {
		if ctx.Err() == nil {
			if err != nil {
				_ = writeDetectionEvent(c.Writer, "error", gin.H{"error": err.Error()})
			} else {
				_ = writeDetectionEvent(c.Writer, "result", record)
			}
		}
		return
	}
	if err != nil {
		if errors.Is(err, modeldetection.ErrInvalidRequest) || errors.Is(err, modeldetection.ErrTargetUnavailable) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, record)
}

func writeDetectionEvent(writer gin.ResponseWriter, event string, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if _, err := writer.WriteString("event: " + event + "\ndata: " + string(body) + "\n\n"); err != nil {
		return err
	}
	writer.Flush()
	return nil
}

func (s *Server) listModelDetectionRuns(c *gin.Context) {
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if err != nil || limit < 1 || limit > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "limit must be between 1 and 100"})
		return
	}
	offset, err := strconv.Atoi(c.DefaultQuery("offset", "0"))
	if err != nil || offset < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "offset must be a non-negative integer"})
		return
	}
	_, err = s.modelDetection()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
		return
	}
	runs, err := s.modelDetectionStore.List(c.Request.Context(), limit+1, offset)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	hasMore := len(runs) > limit
	if hasMore {
		runs = runs[:limit]
	}
	c.JSON(http.StatusOK, gin.H{"runs": runs, "has_more": hasMore})
}

func (s *Server) getModelDetectionRun(c *gin.Context) {
	_, err := s.modelDetection()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
		return
	}
	record, err := s.modelDetectionStore.Get(c.Request.Context(), c.Param("id"))
	if errors.Is(err, modeldetection.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, record)
}
