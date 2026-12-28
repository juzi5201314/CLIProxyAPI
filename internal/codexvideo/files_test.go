package codexvideo

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
)

func TestUploadFileRetriesUsingOriginalContents(t *testing.T) {
	noSleep(t)
	const audio = "RIFF\x00\xff\n"
	transport := &fakeTransport{handle: func(req recordedRequest, index int) *http.Response {
		switch index {
		case 0:
			assertJSONEqual(t, "create", req.Body, `{"file_name":"recording.wav","file_size":7,"use_case":"codex"}`)
			return response(200, "application/json", `{"file_id":"file_audio","upload_url":"`+signedUploadURL+`","upload_headers":{"Content-Type":"audio/wav"}}`)
		case 1, 2:
			if req.Method != "PUT" || req.Body != audio || req.Header.Get("Content-Type") != "audio/wav" || req.Header.Get("Authorization") != "" || req.Header.Get("ChatGPT-Account-ID") != "" {
				t.Fatal("incorrect signed PUT")
			}
			if index == 1 {
				return response(503, "text/plain", "")
			}
			return response(201, "text/plain", "")
		case 3:
			if req.URL != filesURL+"/file_audio/uploaded" || !ojson.Parse(req.Body).IsObject() {
				t.Fatal("unexpected finalization")
			}
			return response(200, "application/json", `{"status":"success","download_url":"https://files.oaiusercontent.com/signed"}`)
		}
		t.Fatal("unexpected extra request")
		return nil
	}}
	uploaded, err := newRemote(transport).UploadFile(t.Context(), "recording.wav", strings.NewReader(audio), int64(len(audio)), "")
	if err != nil || uploaded.ID != "file_audio" || len(transport.all()) != 4 {
		t.Fatalf("id=%q err=%v", uploaded.ID, err)
	}
}

func TestUploadFileSizeAndUpstreamRejection(t *testing.T) {
	transport := &fakeTransport{handle: func(recordedRequest, int) *http.Response {
		return response(http.StatusNotFound, "application/json", `{"error":"private upstream detail"}`)
	}}
	r := newRemote(transport)
	for _, size := range []int64{0, uploadLimit + 1} {
		if _, err := r.UploadFile(t.Context(), "doc.pdf", strings.NewReader("x"), size, ""); err == nil {
			t.Fatalf("accepted size %d", size)
		}
	}
	if len(transport.all()) != 0 {
		t.Fatal("posted an invalid file")
	}
	_, err := r.UploadFile(t.Context(), "doc.pdf", strings.NewReader("x"), 1, "")
	if status, ok := errors.AsType[upstreamStatus](err); !ok || status.StatusCode() != 404 || strings.Contains(err.Error(), "private") || len(transport.all()) != 1 {
		t.Fatalf("bad upstream rejection: %v", err)
	}
}
