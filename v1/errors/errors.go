package errors

import "fmt"

type ErrorCode int

const (
	ErrCodeConfigNotFound   ErrorCode = 1001
	ErrCodeConfigInactive   ErrorCode = 1002
	ErrCodeInvalidRequest   ErrorCode = 2001
	ErrCodeTaskNotFound     ErrorCode = 3001
	ErrCodeDatabaseError    ErrorCode = 5001
	ErrCodeExternalAPIError ErrorCode = 6001
)

type AppError struct {
	Code    ErrorCode
	Message string
	Err     error
}

func (e *AppError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("[%d] %s: %v", e.Code, e.Message, e.Err)
	}
	return fmt.Sprintf("[%d] %s", e.Code, e.Message)
}

func (e *AppError) Unwrap() error {
	return e.Err
}

// Predefined errors
var (
	ErrConfigNotFound = &AppError{Code: ErrCodeConfigNotFound, Message: "config not found"}
	ErrConfigInactive = &AppError{Code: ErrCodeConfigInactive, Message: "config is inactive"}
	ErrInvalidRequest = &AppError{Code: ErrCodeInvalidRequest, Message: "invalid request"}
	ErrTaskNotFound   = &AppError{Code: ErrCodeTaskNotFound, Message: "task not found"}
)

func Wrap(err error, code ErrorCode, msg string) *AppError {
	return &AppError{Code: code, Message: msg, Err: err}
}

func As(err error) (*AppError, bool) {
	if appErr, ok := err.(*AppError); ok {
		return appErr, true
	}
	return nil, false
}

func Is(err error, target *AppError) bool {
	if appErr, ok := err.(*AppError); ok {
		return appErr.Code == target.Code
	}
	return false
}
