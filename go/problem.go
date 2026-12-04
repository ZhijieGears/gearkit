package gearkit

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/ogen-go/ogen/ogenerrors"

	"github.com/ZhijieGears/gearkit/go/datapack"
)

type Problem struct {
	Status    int    `json:"status"`
	Code      string `json:"code"`
	Retryable bool   `json:"retryable"`
	Detail    string `json:"detail,omitempty"`
}

const (
	CodeInvalidRequest   = "gear.invalid_request"
	CodeNotFound         = "gear.not_found"
	CodeMethodNotAllowed = "gear.method_not_allowed"
	CodeTimeout          = "gear.timeout"
	CodeInternal         = "gear.internal"
	CodeDataMissing      = "gear.data_missing"
)

// ogen v1.27.0 hands request decode errors to the Gear's NewError when the
// contract has a default response, not only to the error handler.
func ProblemFor(ctx context.Context, err error) Problem {
	if status := ogenerrors.ErrorCode(err); status >= 400 && status < 500 {
		return Problem{Status: status, Code: CodeInvalidRequest, Detail: err.Error()}
	}
	switch {
	case errors.Is(err, datapack.ErrMissing):
		return Problem{Status: http.StatusServiceUnavailable, Code: CodeDataMissing, Detail: err.Error()}
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
		return Problem{Status: http.StatusGatewayTimeout, Code: CodeTimeout, Retryable: true, Detail: "the time budget ran out"}
	default:
		slog.ErrorContext(ctx, "internal error", "err", err)
		return Problem{Status: http.StatusInternalServerError, Code: CodeInternal}
	}
}

func WriteProblem(w http.ResponseWriter, p Problem) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(struct {
		Type string `json:"type"`
		Problem
	}{"about:blank", p})
}

func ErrorHandler(ctx context.Context, w http.ResponseWriter, _ *http.Request, err error) {
	WriteProblem(w, ProblemFor(ctx, err))
}

func NotFound(w http.ResponseWriter, _ *http.Request) {
	WriteProblem(w, Problem{Status: http.StatusNotFound, Code: CodeNotFound})
}

func MethodNotAllowed(w http.ResponseWriter, _ *http.Request, allowed string) {
	w.Header().Set("Allow", allowed)
	WriteProblem(w, Problem{Status: http.StatusMethodNotAllowed, Code: CodeMethodNotAllowed})
}
