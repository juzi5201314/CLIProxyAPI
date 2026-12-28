package codexvideo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
)

// UploadedFile keeps the signed capability private. It may be used only for
// a credential-free GET to an allowlisted host, never returned as API metadata.
type UploadedFile struct {
	ID          string
	Name        string
	downloadURL string
}

// DownloadRequest never inherits a backend token, cookie or client-supplied URL.
func (f UploadedFile) DownloadRequest(ctx context.Context) (*http.Request, error) {
	target, err := validateUploadURL(f.downloadURL)
	if err != nil {
		return nil, err
	}
	return http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
}

// UploadFile uses the CLI file protocol. A ReaderAt lets blob retries reopen
// the multipart file without keeping another copy of the attachment in RAM.
func (r Remote) UploadFile(ctx context.Context, name string, data io.ReaderAt, size int64, model string) (UploadedFile, error) {
	if err := r.checkAuth(); err != nil {
		return UploadedFile{}, err
	}
	if size <= 0 || data == nil {
		return UploadedFile{}, errors.New("codexvideo: empty upload")
	}
	if size > uploadLimit {
		return UploadedFile{}, fmt.Errorf("codex: file is too large: %d bytes exceeds the limit of %d bytes", size, uploadLimit)
	}
	client := r.httpClient()

	createDoc := ojson.NewDocString(`{}`)
	if err := setAll(createDoc,
		"file_name", name,
		"file_size", size,
		"use_case", fileUseCase,
	); err != nil {
		return UploadedFile{}, err
	}
	if model = strings.TrimSpace(model); model != "" {
		if err := setAll(createDoc,
			"codex_connector_id", videoConnectorID,
			"codex_action_name", videoViewAction,
			"codex_model", model,
		); err != nil {
			return UploadedFile{}, err
		}
	}
	createBody := createDoc.Bytes()
	created, err := r.postBackendJSON(ctx, client, filesURL, createBody)
	if err != nil {
		return UploadedFile{}, err
	}
	var createResp struct {
		FileID             string            `json:"file_id"`
		UploadURL          string            `json:"upload_url"`
		UploadHeaders      map[string]string `json:"upload_headers"`
		PDFC2PAReservation bool              `json:"pdf_c2pa_reservation"`
	}
	if err = json.Unmarshal(created, &createResp); err != nil {
		return UploadedFile{}, fmt.Errorf("codexvideo: decode file create response: %w", err)
	}
	if !validFileID(createResp.FileID) {
		return UploadedFile{}, errors.New("codexvideo: file create response has an invalid file_id")
	}
	uploadURL, err := validateUploadURL(createResp.UploadURL)
	if err != nil {
		return UploadedFile{}, err
	}
	if err = putFileBlob(ctx, client, uploadURL, createResp.UploadHeaders, data, size); err != nil {
		return UploadedFile{}, err
	}

	finalizeDoc := ojson.NewDocString(`{}`)
	if createResp.PDFC2PAReservation {
		if err = finalizeDoc.SetRawBytes("pdf_c2pa_create_request", createBody); err != nil {
			return UploadedFile{}, fmt.Errorf("codexvideo: build finalize request: %w", err)
		}
	}
	file, err := r.finalize(ctx, client, createResp.FileID, finalizeDoc.Bytes())
	if err != nil {
		return UploadedFile{}, err
	}
	if file.Name == "" {
		file.Name = name
	}
	return file, nil
}

func (r Remote) postBackendJSON(ctx context.Context, client *http.Client, target string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("codexvideo: build request: %w", err)
	}
	r.setAuthHeaders(req.Header)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("codexvideo: request %s: %w", target, err)
	}
	defer closeBody(resp)
	if resp.StatusCode >= 400 && resp.StatusCode <= 599 {
		return nil, upstreamStatus{code: resp.StatusCode, beforeUpload: target == filesURL}
	}
	payload, err := readLimited(resp.Body, maxJSONResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("codexvideo: read %s response: %w", target, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("codexvideo: request %s failed with status %d: %s", target, resp.StatusCode, errorBody(payload))
	}
	return payload, nil
}

func (r Remote) finalize(ctx context.Context, client *http.Client, fileID string, body []byte) (UploadedFile, error) {
	target := filesURL + "/" + fileID + "/uploaded"
	for {
		payload, err := r.postBackendJSON(ctx, client, target, body)
		if err != nil {
			return UploadedFile{}, err
		}
		var status struct {
			FileName     string `json:"file_name"`
			Status       string `json:"status"`
			DownloadURL  string `json:"download_url"`
			ErrorMessage string `json:"error_message"`
		}
		if err = json.Unmarshal(payload, &status); err != nil {
			return UploadedFile{}, fmt.Errorf("codexvideo: decode finalize response: %w", err)
		}
		switch status.Status {
		case "success":
			if status.DownloadURL == "" {
				return UploadedFile{}, fmt.Errorf("codexvideo: upload for %s failed: missing download_url", fileID)
			}
			return UploadedFile{ID: fileID, Name: status.FileName, downloadURL: status.DownloadURL}, nil
		case "retry":
			if err = sleepContext(ctx, finalizeRetryDelay); err != nil {
				return UploadedFile{}, err
			}
		default:
			message := status.ErrorMessage
			if message == "" {
				message = "upload finalization returned an error"
			}
			return UploadedFile{}, fmt.Errorf("codexvideo: upload for %s failed: %s", fileID, message)
		}
	}
}
