package media

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
)

type recordedS3Req struct {
	Method      string
	Path        string
	RawQuery    string
	ContentType string
	AuthHeader  string
	Body        []byte
}

type s3StubObject struct {
	ContentType string
	Data        []byte
}

// s3Stub is an in-test S3-compatible HTTP stub recording every request and
// serving object PUT/GET/HEAD/DELETE plus bucket ?policy and ?lifecycle (STORY-06-03).
type s3Stub struct {
	mu        sync.Mutex
	server    *httptest.Server
	requests  []recordedS3Req
	objects   map[string]s3StubObject
	policy    []byte
	lifecycle []byte
	forbidAll bool // return 403 echoing Authorization/request details (I5 test)
	forbidGet bool // return 403 on GET/HEAD object (F25 doctor test)
}

func newS3Stub() *s3Stub {
	s := &s3Stub{
		objects: make(map[string]s3StubObject),
	}
	s.server = httptest.NewServer(http.HandlerFunc(s.serveHTTP))
	return s
}

func (s *s3Stub) Close()      { s.server.Close() }
func (s *s3Stub) URL() string { return s.server.URL }

func (s *s3Stub) Requests() []recordedS3Req {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]recordedS3Req, len(s.requests))
	copy(out, s.requests)
	return out
}

func (s *s3Stub) serveHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	_ = r.Body.Close()

	s.mu.Lock()
	defer s.mu.Unlock()

	s.requests = append(s.requests, recordedS3Req{
		Method:      r.Method,
		Path:        r.URL.Path,
		RawQuery:    r.URL.RawQuery,
		ContentType: r.Header.Get("Content-Type"),
		AuthHeader:  r.Header.Get("Authorization"),
		Body:        append([]byte(nil), body...),
	})

	if s.forbidAll {
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprintf(w, "AccessDenied auth=%s query=%s", r.Header.Get("Authorization"), r.URL.RawQuery)
		return
	}

	q := r.URL.Query()
	if q.Has("policy") {
		switch r.Method {
		case http.MethodGet:
			if len(s.policy) == 0 {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(s.policy)
		case http.MethodPut:
			s.policy = append([]byte(nil), body...)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	if q.Has("lifecycle") {
		switch r.Method {
		case http.MethodGet:
			if len(s.lifecycle) == 0 {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(s.lifecycle)
		case http.MethodPut:
			s.lifecycle = append([]byte(nil), body...)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	// Object path: /{bucket}/{key...}
	objKey := strings.TrimPrefix(r.URL.Path, "/")
	switch r.Method {
	case http.MethodPut:
		s.objects[objKey] = s3StubObject{
			ContentType: r.Header.Get("Content-Type"),
			Data:        append([]byte(nil), body...),
		}
		w.WriteHeader(http.StatusOK)
	case http.MethodGet, http.MethodHead:
		if s.forbidGet {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		obj, ok := s.objects[objKey]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", obj.ContentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(obj.Data)))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(obj.Data)
		}
	case http.MethodDelete:
		if _, ok := s.objects[objKey]; !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		delete(s.objects, objKey)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}
