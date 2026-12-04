package gearkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ogen-go/ogen/ogenerrors"
	"github.com/ogen-go/ogen/validate"

	"github.com/ZhijieGears/gearkit/go/datapack"
)

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("content type %q", ct)
	}
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestProblemFor(t *testing.T) {
	ctx := context.Background()
	p := ProblemFor(ctx, fmt.Errorf("work: %w", context.DeadlineExceeded))
	if p.Status != 504 || p.Code != CodeTimeout || !p.Retryable {
		t.Fatalf("deadline: %+v", p)
	}
	p = ProblemFor(ctx, fmt.Errorf("op: %w", &ogenerrors.DecodeRequestError{OperationContext: ogenerrors.OperationContext{Name: "op"}, Err: errors.New("bad json")}))
	if p.Status != 400 || p.Code != CodeInvalidRequest || p.Retryable {
		t.Fatalf("decode: %+v", p)
	}
	p = ProblemFor(ctx, fmt.Errorf("%w: iso639-2", datapack.ErrMissing))
	if p.Status != 503 || p.Code != CodeDataMissing || p.Retryable || p.Detail != "data package is not installed: iso639-2" {
		t.Fatalf("data missing: %+v", p)
	}
	p = ProblemFor(ctx, errors.New("secret cause"))
	if p.Status != 500 || p.Code != CodeInternal || p.Retryable || p.Detail != "" {
		t.Fatalf("internal: %+v", p)
	}
}

func TestErrorHandler(t *testing.T) {
	rec := httptest.NewRecorder()
	ErrorHandler(context.Background(), rec, nil, &validate.InvalidContentTypeError{ContentType: "text/plain"})
	m := decode(t, rec)
	if rec.Code != 415 || m["code"] != CodeInvalidRequest || m["retryable"] != false || m["type"] != "about:blank" {
		t.Fatalf("bad content type: %d %v", rec.Code, m)
	}
	rec = httptest.NewRecorder()
	ErrorHandler(context.Background(), rec, nil, errors.New("boom"))
	if m := decode(t, rec); rec.Code != 500 || m["code"] != CodeInternal {
		t.Fatalf("internal: %d %v", rec.Code, m)
	}
}

func TestNotFoundAndMethod(t *testing.T) {
	rec := httptest.NewRecorder()
	NotFound(rec, nil)
	if m := decode(t, rec); rec.Code != 404 || m["code"] != CodeNotFound {
		t.Fatalf("not found: %d %v", rec.Code, m)
	}
	rec = httptest.NewRecorder()
	MethodNotAllowed(rec, nil, http.MethodPost)
	if m := decode(t, rec); rec.Code != 405 || m["code"] != CodeMethodNotAllowed || rec.Header().Get("Allow") != "POST" {
		t.Fatalf("method: %d %v", rec.Code, m)
	}
}
