package graph

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

type graphErrorEnvelope struct {
	Error *graphErrorBody `json:"error"`
}

type graphErrorBody struct {
	Message   string `json:"message"`
	UserMsg   string `json:"error_user_msg"`
	UserTitle string `json:"error_user_title"`
	Type      string `json:"type"`
	Code      int    `json:"code"`
	Subcode   int    `json:"error_subcode"`
	FBTraceID string `json:"fbtrace_id"`
}

// Classify decodes a non-2xx Meta Graph API response and maps it to a typed *errs.Error
// using errorTable. It never panics on malformed or arbitrary input (STORY-04-01 AC6..AC8).
func Classify(status int, body []byte) *errs.Error {
	return classifyResponse(status, body, nil, time.Time{})
}

func classifyResponse(status int, body []byte, hdr http.Header, now time.Time) *errs.Error {
	var env graphErrorEnvelope
	if len(body) > 0 && json.Unmarshal(body, &env) == nil && env.Error != nil && hasGraphErrorFields(env.Error) {
		ge := env.Error
		upstream := errs.UpstreamError{
			Code:      ge.Code,
			Subcode:   ge.Subcode,
			FBTraceID: ge.FBTraceID,
			Message:   ge.Message,
		}
		if rule, ok := matchRule(ge); ok {
			opts := []errs.Option{
				errs.WithUpstream(upstream),
				errs.WithHint(rule.Hint),
			}
			if rule.DefaultRetryS > 0 {
				retryS := rule.DefaultRetryS
				if d, ok := parseRetryAfterHeader(hdr, now); ok {
					if secs := int(d.Seconds()); secs > 0 {
						retryS = secs
					}
				}
				opts = append(opts, errs.WithDetails{"retry_after_s": retryS})
			}
			e := errs.New(rule.ErrCode, fmt.Sprintf("meta graph error %d", ge.Code), opts...)
			e.Category = rule.Category
			e.Retryable = rule.Retryable
			return e
		}
		if status >= 500 && status <= 599 {
			return errs.New(errs.CodeUnavailable, fmt.Sprintf("meta HTTP %d (code %d)", status, ge.Code),
				errs.WithUpstream(upstream),
				errs.WithHint(hintUnavailable),
			)
		}
		return errs.New(errs.CodeUpstreamError, fmt.Sprintf("meta graph error %d", ge.Code),
			errs.WithUpstream(upstream),
		)
	}

	upstream := errs.UpstreamError{
		Code:    status,
		Message: strings.TrimSpace(string(body)),
	}
	if status >= 500 && status <= 599 {
		return errs.New(errs.CodeUnavailable, fmt.Sprintf("meta HTTP %d", status),
			errs.WithUpstream(upstream),
			errs.WithHint(hintUnavailable),
		)
	}
	return errs.New(errs.CodeUpstreamError, fmt.Sprintf("meta HTTP %d", status),
		errs.WithUpstream(upstream),
	)
}

func hasGraphErrorFields(ge *graphErrorBody) bool {
	return ge.Code != 0 || ge.Subcode != 0 || ge.Message != "" || ge.Type != "" || ge.FBTraceID != ""
}

func matchRule(ge *graphErrorBody) (ErrorRule, bool) {
	msgLower := strings.ToLower(ge.Message)
	userMsgLower := strings.ToLower(ge.UserMsg)
	for _, r := range errorTable {
		if r.Code != 0 && r.Code != ge.Code {
			continue
		}
		if r.Subcode != 0 && r.Subcode != ge.Subcode {
			continue
		}
		if r.Type != "" && !strings.EqualFold(r.Type, ge.Type) {
			continue
		}
		if r.MessageContains != "" {
			needle := strings.ToLower(r.MessageContains)
			if !strings.Contains(msgLower, needle) && !strings.Contains(userMsgLower, needle) {
				continue
			}
		}
		return r, true
	}
	return ErrorRule{}, false
}
