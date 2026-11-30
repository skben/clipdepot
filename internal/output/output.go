// Package output defines the stable JSON envelope, error codes and exit codes.
package output

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// SchemaVersion is bumped only on incompatible changes to JSON output.
const SchemaVersion = 1

// Exit codes (SPEC §4).
const (
	ExitOK            = 0
	ExitError         = 1
	ExitUsage         = 2
	ExitNotFound      = 3
	ExitDaemonDown    = 4
	ExitUnsupported   = 5
	ExitInvalidConfig = 6
)

// Stable error codes.
const (
	CodeNotFound         = "not_found"
	CodeInvalidArgument  = "invalid_argument"
	CodeDaemonNotRunning = "daemon_not_running"
	CodeUnsupported      = "unsupported_platform"
	CodeInvalidConfig    = "invalid_config"
	CodeInternal         = "internal"
)

// Error is an error with a stable code and exit status.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Exit    int    `json:"-"`
}

func (e *Error) Error() string { return e.Message }

// Errorf builds an *Error.
func Errorf(code string, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Exit: exitFor(code)}
}

func exitFor(code string) int {
	switch code {
	case CodeNotFound:
		return ExitNotFound
	case CodeInvalidArgument:
		return ExitUsage
	case CodeDaemonNotRunning:
		return ExitDaemonDown
	case CodeUnsupported:
		return ExitUnsupported
	case CodeInvalidConfig:
		return ExitInvalidConfig
	default:
		return ExitError
	}
}

// AsError converts any error into an *Error (internal if unknown).
func AsError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Code: CodeInternal, Message: err.Error(), Exit: ExitError}
}

// Envelope wraps successful JSON output.
type Envelope struct {
	SchemaVersion int `json:"schema_version"`
	Data          any `json:"data"`
}

type errorEnvelope struct {
	SchemaVersion int    `json:"schema_version"`
	Error         *Error `json:"error"`
}

// WriteJSON writes data wrapped in the envelope.
func WriteJSON(w io.Writer, data any, pretty bool) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if pretty {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(Envelope{SchemaVersion: SchemaVersion, Data: data})
}

// WriteErrorJSON writes an error envelope.
func WriteErrorJSON(w io.Writer, err *Error) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(errorEnvelope{SchemaVersion: SchemaVersion, Error: err})
}
