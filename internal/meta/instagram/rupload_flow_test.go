package instagram_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
)

func TestRuploadEndpoint_CanonicalAndDefaultVersion(t *testing.T) {
	got := instagram.RuploadEndpoint("", "178900001")
	want := "https://rupload.facebook.com/ig-api-upload/" + instagram.DefaultAPIVersion + "/178900001"
	if got != want {
		t.Fatalf("RuploadEndpoint('', '178900001') = %q, want %q", got, want)
	}

	gotV := instagram.RuploadEndpoint("v23.0", "178900002")
	wantV := "https://rupload.facebook.com/ig-api-upload/v23.0/178900002"
	if gotV != wantV {
		t.Fatalf("RuploadEndpoint('v23.0', '178900002') = %q, want %q", gotV, wantV)
	}
}

func TestRupload_UploadResumableVideo_ExactHeadersAndBody(t *testing.T) {
	const (
		secretToken = "IGAA_SECRET_RUPLOAD_TOKEN_12345"
		containerID = "17999000111222"
	)
	payload := []byte("fake-mp4-binary-payload-0123456789")

	var (
		gotMethod      string
		gotPath        string
		gotAuth        string
		gotOffset      string
		gotFileSize    string
		gotContentType string
		gotBody        []byte
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotOffset = r.Header.Get("offset")
		gotFileSize = r.Header.Get("file_size")
		gotContentType = r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		gotBody = b
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer srv.Close()

	client := instagram.NewRuploadClient(
		instagram.WithRuploadBaseURL(srv.URL),
		instagram.WithRuploadAPIVersion("v22.0"),
		instagram.WithRuploadHTTPClient(srv.Client()),
	)

	err := client.UploadResumableVideo(context.Background(), secretToken, containerID, bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		t.Fatalf("UploadResumableVideo: %v", err)
	}

	if gotMethod != http.MethodPost {
		t.Errorf("method = %q, want POST", gotMethod)
	}
	wantPath := "/ig-api-upload/v22.0/" + containerID
	if gotPath != wantPath {
		t.Errorf("path = %q, want %q", gotPath, wantPath)
	}
	if gotAuth != "OAuth "+secretToken {
		t.Errorf("Authorization = %q, want %q", gotAuth, "OAuth "+secretToken)
	}
	if gotOffset != "0" {
		t.Errorf("offset = %q, want 0", gotOffset)
	}
	if gotFileSize != "34" {
		t.Errorf("file_size = %q, want 34", gotFileSize)
	}
	if gotContentType != "application/octet-stream" {
		t.Errorf("Content-Type = %q, want application/octet-stream", gotContentType)
	}
	if !bytes.Equal(gotBody, payload) {
		t.Errorf("body mismatch: got %q, want %q", gotBody, payload)
	}
}

func TestRupload_UploadResumableVideo_Validation(t *testing.T) {
	client := instagram.NewRuploadClient()
	r := bytes.NewReader([]byte("data"))

	cases := []struct {
		name        string
		token       string
		containerID string
		body        io.Reader
		size        int64
	}{
		{"empty token", "", "c1", r, 4},
		{"empty container", "tok", "", r, 4},
		{"nil body", "tok", "c1", nil, 4},
		{"zero size", "tok", "c1", r, 0},
		{"negative size", "tok", "c1", r, -5},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := client.UploadResumableVideo(context.Background(), tc.token, tc.containerID, tc.body, tc.size)
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			de, ok := errs.As(err)
			if !ok || de.Code != errs.CodeInvalidArgument {
				t.Fatalf("err = %v, want CodeInvalidArgument", err)
			}
		})
	}
}

func TestRupload_UploadResumableVideo_BlocksRedirectAndNeverLeaksToken(t *testing.T) {
	const secretToken = "IGAA_REDIRECT_LEAK_GUARD_TOKEN"

	var evilHits atomic.Int32
	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer evilSrv.Close()

	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evilSrv.URL+"/steal?tok="+secretToken, http.StatusFound)
	}))
	defer redirectSrv.Close()

	client := instagram.NewRuploadClient(
		instagram.WithRuploadBaseURL(redirectSrv.URL),
		instagram.WithRuploadHTTPClient(redirectSrv.Client()),
	)

	payload := []byte("video-bytes")
	err := client.UploadResumableVideo(context.Background(), secretToken, "c_redir", bytes.NewReader(payload), int64(len(payload)))
	if err == nil {
		t.Fatalf("expected error on 302 redirect, got nil")
	}
	if evilHits.Load() != 0 {
		t.Fatalf("redirect target was hit %d times, want 0 (NFR-29-1)", evilHits.Load())
	}
	if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("error message leaked raw token: %q", err.Error())
	}
}

type stallingReader struct {
	blockCh chan struct{}
}

func (s *stallingReader) Read([]byte) (int, error) {
	<-s.blockCh
	return 0, io.EOF
}

func TestRupload_UploadResumableVideo_StallTimeout(t *testing.T) {
	const secretToken = "IGAA_STALL_SECRET_TOKEN"

	t.Run("server response stall", func(t *testing.T) {
		done := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			select {
			case <-done:
			case <-r.Context().Done():
			}
		}))
		defer func() {
			close(done)
			srv.Close()
		}()

		client := instagram.NewRuploadClient(
			instagram.WithRuploadBaseURL(srv.URL),
			instagram.WithRuploadStallTimeout(80*time.Millisecond),
			instagram.WithRuploadHTTPClient(srv.Client()),
		)

		payload := []byte("small-video")
		err := client.UploadResumableVideo(context.Background(), secretToken, "c_stall", bytes.NewReader(payload), int64(len(payload)))
		if err == nil {
			t.Fatalf("expected stall timeout error, got nil")
		}
		if strings.Contains(err.Error(), secretToken) {
			t.Fatalf("error leaked token: %q", err.Error())
		}
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeUpstreamError || de.Details["reason"] != "stall_timeout" {
			t.Fatalf("err = %v, want CodeUpstreamError with reason=stall_timeout", err)
		}
	})

	t.Run("body reader stall", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		blockCh := make(chan struct{})
		defer close(blockCh)

		client := instagram.NewRuploadClient(
			instagram.WithRuploadBaseURL(srv.URL),
			instagram.WithRuploadStallTimeout(80*time.Millisecond),
			instagram.WithRuploadHTTPClient(srv.Client()),
		)

		err := client.UploadResumableVideo(context.Background(), secretToken, "c_read_stall", &stallingReader{blockCh: blockCh}, 1024)
		if err == nil {
			t.Fatalf("expected stall timeout error on stalled reader, got nil")
		}
		if strings.Contains(err.Error(), secretToken) {
			t.Fatalf("error leaked token: %q", err.Error())
		}
	})
}

func TestRupload_UploadResumableVideo_ErrorResponseRedactsToken(t *testing.T) {
	const secretToken = "IGAA_ECHOED_TOKEN_987654"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid upload for token ` + secretToken + `","code":100,"fbtrace_id":"trace-1"}}`))
	}))
	defer srv.Close()

	client := instagram.NewRuploadClient(
		instagram.WithRuploadBaseURL(srv.URL),
		instagram.WithRuploadHTTPClient(srv.Client()),
	)

	payload := []byte("bad-video")
	err := client.UploadResumableVideo(context.Background(), secretToken, "c_err", bytes.NewReader(payload), int64(len(payload)))
	if err == nil {
		t.Fatalf("expected error on 400 response, got nil")
	}
	if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("error leaked raw token: %q", err.Error())
	}
	de, ok := errs.As(err)
	if !ok || de.Code != errs.CodeUpstreamError {
		t.Fatalf("err = %v, want CodeUpstreamError", err)
	}
}
