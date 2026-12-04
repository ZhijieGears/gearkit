package gearkit

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/ogen-go/ogen/ogenerrors"
)

// Problem is the error body every Gear returns (RFC 9457 with a reason code
// and whether the same request may succeed later).
type Problem struct {
	Status    int    `json:"status"`
	Code      string `json:"code"`
	Retryable bool   `json:"retryable"`
	Detail    string `json:"detail,omitempty"`
}

// Reason codes shared by all Gears; a Gear's own codes are written in its contract.
const (
	CodeInvalidRequest   = "gear.invalid_request"
	CodeNotFound         = "gear.not_found"
	CodeMethodNotAllowed = "gear.method_not_allowed"
	CodeTimeout          = "gear.timeout"
	CodeInternal         = "gear.internal"
)

// ProblemFor classifies an error returned while handling a request: running
// out of the caller's time budget may succeed on retry; anything else
// unexpected is an internal error, logged with its cause and returned without it.
func ProblemFor(ctx context.Context, err error) Problem {
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
		return Problem{Status: http.StatusGatewayTimeout, Code: CodeTimeout, Retryable: true, Detail: "the time budget ran out"}
	default:
		slog.ErrorContext(ctx, "internal error", "err", err)
		return Problem{Status: http.StatusInternalServerError, Code: CodeInternal}
	}
}

// WriteProblem writes p as application/problem+json.
func WriteProblem(w http.ResponseWriter, p Problem) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(struct {
		Type string `json:"type"`
		Problem
	}{"about:blank", p})
}

// ErrorHandler answers requests the generated server rejects before they reach
// the Gear (body that does not decode or does not satisfy the contract) with a
// problem. Pass it as the generated server's error handler.
func ErrorHandler(ctx context.Context, w http.ResponseWriter, _ *http.Request, err error) {
	status := ogenerrors.ErrorCode(err)
	switch {
	case status >= 400 && status < 500:
		WriteProblem(w, Problem{Status: status, Code: CodeInvalidRequest, Detail: err.Error()})
	default:
		p := ProblemFor(ctx, err)
		WriteProblem(w, p)
	}
}

// NotFound answers a path that is not an operation of the contract.
func NotFound(w http.ResponseWriter, _ *http.Request) {
	WriteProblem(w, Problem{Status: http.StatusNotFound, Code: CodeNotFound})
}

// MethodNotAllowed answers a known path called with the wrong method.
func MethodNotAllowed(w http.ResponseWriter, _ *http.Request, allowed string) {
	w.Header().Set("Allow", allowed)
	WriteProblem(w, Problem{Status: http.StatusMethodNotAllowed, Code: CodeMethodNotAllowed})
}
