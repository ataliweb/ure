package errors

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Exit codes matching the canonical URE v1 contract.
const (
	ExitOK              = 0
	ExitGeneral         = 1
	ExitInvalidInput    = 2
	ExitNotFound        = 3
	ExitIntegrity       = 4
	ExitPolicy          = 5
	ExitHealthCheckFail = 6
	ExitLocked          = 7
)

// Canonical machine-readable error codes.
const (
	CodeInternal          = "ERR_INTERNAL"
	CodeIO                = "ERR_IO"
	CodeInvalidInput      = "ERR_INVALID_INPUT"
	CodeConfig            = "ERR_CONFIG"
	CodeNotFound          = "ERR_NOT_FOUND"
	CodeIntegrity         = "ERR_INTEGRITY"
	CodeSignature         = "ERR_SIGNATURE"
	CodeCrypto            = "ERR_CRYPTO"
	CodePolicy            = "ERR_POLICY"
	CodeApprovalRequired  = "ERR_APPROVAL_REQUIRED"
	CodeWORMLocked        = "ERR_WORM_LOCKED"
	CodeHealthCheckFailed = "ERR_HEALTH_CHECK_FAILED"
	CodeLocked            = "ERR_LOCKED"
)

// Error is the structured error type used across URE packages.
type Error struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	ExitCode int    `json:"exit_code"`
	Cause    error  `json:"-"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func New(code string, exitCode int, msg string) *Error {
	return &Error{Code: code, ExitCode: exitCode, Message: msg}
}

func Wrap(code string, exitCode int, msg string, cause error) *Error {
	return &Error{Code: code, ExitCode: exitCode, Message: msg, Cause: cause}
}

func Internal(msg string, cause error) *Error {
	return Wrap(CodeInternal, ExitGeneral, msg, cause)
}

func IO(msg string, cause error) *Error {
	return Wrap(CodeIO, ExitGeneral, msg, cause)
}

func InvalidInput(msg string) *Error {
	return New(CodeInvalidInput, ExitInvalidInput, msg)
}

func InvalidInputf(format string, args ...any) *Error {
	return New(CodeInvalidInput, ExitInvalidInput, fmt.Sprintf(format, args...))
}

func Config(msg string, cause error) *Error {
	return Wrap(CodeConfig, ExitInvalidInput, msg, cause)
}

func NotFound(msg string) *Error {
	return New(CodeNotFound, ExitNotFound, msg)
}

func NotFoundf(format string, args ...any) *Error {
	return New(CodeNotFound, ExitNotFound, fmt.Sprintf(format, args...))
}

func Integrity(msg string, cause error) *Error {
	return Wrap(CodeIntegrity, ExitIntegrity, msg, cause)
}

func Signature(msg string, cause error) *Error {
	return Wrap(CodeSignature, ExitIntegrity, msg, cause)
}

func Crypto(msg string, cause error) *Error {
	return Wrap(CodeCrypto, ExitIntegrity, msg, cause)
}

func Policy(msg string) *Error {
	return New(CodePolicy, ExitPolicy, msg)
}

func ApprovalRequired(msg string) *Error {
	return New(CodeApprovalRequired, ExitPolicy, msg)
}

func WORMLocked(msg string) *Error {
	return New(CodeWORMLocked, ExitPolicy, msg)
}

func HealthCheckFailed(msg string) *Error {
	return New(CodeHealthCheckFailed, ExitHealthCheckFail, msg)
}

func Locked(msg string, cause error) *Error {
	return Wrap(CodeLocked, ExitLocked, msg, cause)
}

// ExitCodeFor returns the canonical CLI exit code for err.
func ExitCodeFor(err error) int {
	if err == nil {
		return ExitOK
	}
	var ue *Error
	if errors.As(err, &ue) {
		return ue.ExitCode
	}
	return ExitGeneral
}

// CodeFor returns the canonical error code string for err.
func CodeFor(err error) string {
	if err == nil {
		return ""
	}
	var ue *Error
	if errors.As(err, &ue) {
		return ue.Code
	}
	return CodeInternal
}

// IsCode reports whether err wraps a URE Error with the given code.
func IsCode(err error, code string) bool {
	var ue *Error
	if errors.As(err, &ue) {
		return ue.Code == code
	}
	return false
}

// WithReport returns the JSON object of a report with an "error" member added, so that clients get
// both what happened and why the operation counts as failed.
func WithReport(report any, err error) map[string]any {
	out := map[string]any{}
	if raw, merr := json.Marshal(report); merr == nil {
		_ = json.Unmarshal(raw, &out)
	}
	out["error"] = map[string]any{"code": CodeFor(err), "message": err.Error(), "exit_code": ExitCodeFor(err)}
	return out
}
