package modeldetection

import (
	"errors"
	"fmt"
	"time"

	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

var ErrNotFound = errors.New("model detection result not found")
var ErrTargetUnavailable = errors.New("the selected provider and model are unavailable")
var ErrInvalidRequest = errors.New("invalid model detection request")

func invalidRequest(message string) error {
	return fmt.Errorf("%w: %s", ErrInvalidRequest, message)
}

type Target struct {
	ID               string `json:"id"`
	AuthID           string `json:"auth_id"`
	Provider         string `json:"provider"`
	Name             string `json:"name"`
	Model            string `json:"model"`
	Protocol         string `json:"protocol"`
	Unpublished      bool   `json:"unpublished,omitempty"`
	DisabledProvider bool   `json:"disabled_provider,omitempty"`
	Source           string `json:"source,omitempty"`
	Kind             string `json:"kind,omitempty"`
	probeAuth        *coreauth.Auth
	probeConfig      *config.Config
}

type Credential struct {
	AuthID           string `json:"auth_id"`
	Name             string `json:"name"`
	Protocol         string `json:"protocol"`
	DisabledProvider bool   `json:"disabled_provider,omitempty"`
	Source           string `json:"source,omitempty"`
	Kind             string `json:"kind,omitempty"`
}

type Progress struct {
	Phase         string `json:"phase"`
	Index         int    `json:"index"`
	Count         int    `json:"count"`
	ExpectedCount int    `json:"expected_count"`
}

type Options struct {
	Protocol     string `json:"protocol"`
	ProtocolMode string `json:"protocol_mode"`
	Count        int    `json:"count"`
	Parallel     int    `json:"parallel"`
	Stream       bool   `json:"stream"`
	Effort       string `json:"effort"`
}

type RunRequest struct {
	TargetID string `json:"target_id"`
	AuthID   string `json:"auth_id"`
	Model    string `json:"model"`
	Protocol string `json:"protocol"`
	Count    int    `json:"count"`
	Parallel int    `json:"parallel"`
	Stream   bool   `json:"stream"`
	Effort   string `json:"effort"`
}

type Record struct {
	ID         string            `json:"id"`
	CreatedAt  time.Time         `json:"created_at"`
	Target     Target            `json:"target"`
	Options    Options           `json:"options"`
	Challenges []lmfpd.Challenge `json:"challenges"`
	Samples    []lmfpd.Sample    `json:"samples"`
	Analysis   *lmfpd.Analysis   `json:"analysis"`
	Error      string            `json:"error,omitempty"`
}

type Summary struct {
	ID             string    `json:"id"`
	CreatedAt      time.Time `json:"created_at"`
	Provider       string    `json:"provider"`
	Name           string    `json:"name"`
	Model          string    `json:"model"`
	Protocol       string    `json:"protocol"`
	Decision       string    `json:"decision"`
	Prediction     string    `json:"prediction"`
	PredictionName string    `json:"prediction_name"`
	Probability    *float64  `json:"probability"`
}
