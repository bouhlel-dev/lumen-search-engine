package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/lumen-search/lumen/internal/cluster"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// APIError is an AIP-193 style error.
type APIError struct {
	HTTPStatus int    `json:"-"`
	Code       int    `json:"code"`
	Message    string `json:"message"`
	Status     string `json:"status"`
	Details    []any  `json:"details,omitempty"`
}

func (e *APIError) Error() string { return e.Message }

func InvalidArgument(format string, args ...any) *APIError {
	return &APIError{HTTPStatus: 400, Code: 400, Status: "INVALID_ARGUMENT", Message: fmt.Sprintf(format, args...)}
}
func NotFound(format string, args ...any) *APIError {
	return &APIError{HTTPStatus: 404, Code: 404, Status: "NOT_FOUND", Message: fmt.Sprintf(format, args...)}
}
func AlreadyExists(format string, args ...any) *APIError {
	return &APIError{HTTPStatus: 409, Code: 409, Status: "ALREADY_EXISTS", Message: fmt.Sprintf(format, args...)}
}
func Internal(format string, args ...any) *APIError {
	return &APIError{HTTPStatus: 500, Code: 500, Status: "INTERNAL", Message: fmt.Sprintf(format, args...)}
}

func asAPIError(err error) *APIError {
	if err == nil { return nil }
	var ae *APIError
	if errors.As(err, &ae) { return ae }
	if errors.Is(err, cluster.ErrNotFound) { return NotFound("%s", err.Error()) }
	if errors.Is(err, cluster.ErrAlreadyExists) { return AlreadyExists("%s", err.Error()) }
	if errors.Is(err, cluster.ErrBadRequest) { return InvalidArgument("%s", err.Error()) }
	return Internal("%s", err.Error())
}

func WriteError(w http.ResponseWriter, err error) {
	ae := asAPIError(err)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(ae.HTTPStatus)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": ae})
}

func WriteJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func grpcError(err error) error {
	if err == nil { return nil }
	ae := asAPIError(err)
	switch ae.Status {
	case "NOT_FOUND":
		return status.Error(codes.NotFound, ae.Message)
	case "ALREADY_EXISTS":
		return status.Error(codes.AlreadyExists, ae.Message)
	case "INVALID_ARGUMENT":
		return status.Error(codes.InvalidArgument, ae.Message)
	default:
		return status.Error(codes.Internal, ae.Message)
	}
}
