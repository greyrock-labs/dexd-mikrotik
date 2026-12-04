package technitium

import (
	"errors"
	"fmt"
)

const (
	errorBodyLimit     = 512
	statusOK           = "ok"
	statusInvalidToken = "invalid-token"
)

// APIError is a failed API call: either a non-2xx HTTP status, or a JSON
// envelope whose status is not "ok" (Technitium reports most failures with
// HTTP 200).
type APIError struct {
	Operation  string
	URL        string
	StatusCode int
	Status     string // envelope status: "error", "invalid-token", "2fa-required"; empty for HTTP errors
	Message    string
}

func (e *APIError) Error() string {
	if e.Status != "" {
		return fmt.Sprintf("technitium API error during %s %s: %s: %s", e.Operation, e.URL, e.Status, e.Message)
	}
	return fmt.Sprintf("technitium API error during %s %s: HTTP %d: %s", e.Operation, e.URL, e.StatusCode, e.Message)
}

// IsInvalidToken reports whether err is an expired or unknown token.
func IsInvalidToken(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == statusInvalidToken
}

// NetworkError is a transport-level failure.
type NetworkError struct {
	Operation string
	URL       string
	Err       error
}

func (e *NetworkError) Error() string {
	return fmt.Sprintf("technitium network error during %s %s: %v", e.Operation, e.URL, e.Err)
}

func (e *NetworkError) Unwrap() error { return e.Err }

// DataError is a failure encoding a request or decoding a response.
type DataError struct {
	Operation string
	DataType  string
	Err       error
}

func (e *DataError) Error() string {
	return fmt.Sprintf("technitium data error during %s of %s: %v", e.Operation, e.DataType, e.Err)
}

func (e *DataError) Unwrap() error { return e.Err }

// UnsupportedRecordError is a record dexd-technitium will not write.
type UnsupportedRecordError struct {
	Name       string
	RecordType string
	Reason     string
}

func (e *UnsupportedRecordError) Error() string {
	return fmt.Sprintf("unsupported DNS record %s %s: %s", e.RecordType, e.Name, e.Reason)
}
