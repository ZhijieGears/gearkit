package gearkit

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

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
	CodeDatabaseMissing  = "gear.database_missing"
	CodeDatabaseBusy     = "gear.database_unavailable"
)

var (
	ErrDatabaseMissing     = errors.New("no database is configured")
	ErrDatabaseUnavailable = errors.New("the database cannot be reached")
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
	case errors.Is(err, ErrDatabaseMissing):
		return Problem{Status: http.StatusServiceUnavailable, Code: CodeDatabaseMissing, Detail: ErrDatabaseMissing.Error()}
	case databaseUnavailable(err):
		slog.WarnContext(ctx, "database unavailable", "err", err)
		return Problem{Status: http.StatusServiceUnavailable, Code: CodeDatabaseBusy, Retryable: true, Detail: "the database is busy or cannot be reached"}
	case databaseState(err) == "57014":
		return Problem{Status: http.StatusGatewayTimeout, Code: CodeTimeout, Retryable: true, Detail: "the database ended a statement that ran too long"}
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
		return Problem{Status: http.StatusGatewayTimeout, Code: CodeTimeout, Retryable: true, Detail: "the time budget ran out"}
	default:
		slog.ErrorContext(ctx, "internal error", "err", err)
		return Problem{Status: http.StatusInternalServerError, Code: CodeInternal}
	}
}

// databaseState is the SQLSTATE of an error the server reported. pgx v5.13.0's pgconn.PgError has the method; asking
// for the method keeps pgx out of the Gears without stored data.
func databaseState(err error) string {
	if e, ok := errors.AsType[interface {
		error
		SQLState() string
	}](err); ok {
		return e.SQLState()
	}
	return ""
}

// The classes and codes of https://www.postgresql.org/docs/18/errcodes-appendix.html where the same statement may
// well succeed later: connection exceptions, insufficient resources, the server shutting down or starting up,
// serialization failure, deadlock, and a lock or an open transaction given up at its time limit.
func databaseUnavailable(err error) bool {
	if errors.Is(err, ErrDatabaseUnavailable) || connectionClosed(err) {
		return true
	}
	switch state := databaseState(err); state {
	case "57P01", "57P02", "57P03", "57P05", "40001", "40P01", "55P03", "25P03":
		return true
	default:
		return strings.HasPrefix(state, "08") || strings.HasPrefix(state, "53")
	}
}

// pgx v5.13.0 reports a connection lost during Exec without arguments only as its pgconn.ErrConnClosed, without the
// network error before it; only its text tells it apart here, where pgx is not imported.
func connectionClosed(err error) bool {
	for next := err; next != nil; next = errors.Unwrap(next) {
		err = next
	}
	return err != nil && err.Error() == "conn closed"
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
