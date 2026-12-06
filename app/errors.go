package app

import (
	"errors"
	"fmt"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
	"github.com/anasaljboor/tazsh/internal/core"
)

// Error is every error the app returns: a stable code, a message for people, and details.
// It never holds secrets or key material.
type Error struct {
	Code       pb.ErrorCode
	Message    string
	Field      string   // INVALID_ARGUMENT, NOT_FOUND, AMBIGUOUS: the request field, e.g. "patch.settings.port"
	Candidates []string // AMBIGUOUS
	Dependants []string // IN_USE: "host acme / prod / db-1", "group acme"
	Tried      []string // AUTH_FAILED
	Mismatch   *pb.HostKeyMismatch
	KeyFile    *pb.KeyFile   // KEY_FILE_UNREADABLE, KEY_PASSPHRASE_WRONG
	Warnings   []*pb.Warning // raised before the request failed
}

func (e *Error) Error() string { return e.Message }

// Proto is e as it crosses the API.
func (e *Error) Proto() *pb.Error {
	return &pb.Error{Code: e.Code, Message: e.Message, Field: e.Field, Candidates: e.Candidates,
		Dependants: e.Dependants, Tried: e.Tried, HostKeyMismatch: e.Mismatch, Warnings: e.Warnings, KeyFile: e.KeyFile}
}

func errorf(code pb.ErrorCode, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

func invalid(field, format string, a ...any) *Error {
	e := errorf(pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, format, a...)
	e.Field = field
	return e
}

// lookupError is a failed core lookup of the ref in field: NOT_FOUND or AMBIGUOUS, same message.
func lookupError(field string, err error) *Error {
	e := &Error{Code: pb.ErrorCode_ERROR_CODE_NOT_FOUND, Message: err.Error(), Field: field}
	var amb *core.AmbiguousError
	if errors.As(err, &amb) {
		e.Code, e.Candidates = pb.ErrorCode_ERROR_CODE_AMBIGUOUS, amb.Candidates
	}
	return e
}

// asError makes err an *Error: an *Error passes through, anything else is INTERNAL.
func asError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Code: pb.ErrorCode_ERROR_CODE_INTERNAL, Message: err.Error()}
}
