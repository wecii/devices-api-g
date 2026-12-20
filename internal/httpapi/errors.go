package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"devices-api/internal/device"
)

type apiError struct {
	status  int
	code    string
	message string
}

func invalid(message string) *apiError {
	return &apiError{400, "invalid_input", message}
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (e *apiError) write(w http.ResponseWriter) {
	type detail struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	writeJSON(w, e.status, struct {
		Error detail `json:"error"`
	}{detail{e.code, e.message}})
}

func (a *API) writeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, device.ErrInvalid):
		message := strings.TrimPrefix(err.Error(), "invalid input: ")
		invalid(message).write(w)
	case errors.Is(err, device.ErrNotFound):
		(&apiError{404, "device_not_found", "Device not found."}).write(w)
	case errors.Is(err, device.ErrInUseUpdate):
		(&apiError{409, "device_in_use", "Name and brand cannot be changed while the device is in use."}).write(w)
	case errors.Is(err, device.ErrInUseDelete):
		(&apiError{409, "device_in_use", "A device in use cannot be deleted."}).write(w)
	case errors.Is(err, device.ErrUnknownDeviceBrand):
		(&apiError{422, "unknown_device_brand", "Choose an existing brand from GET /brands."}).write(w)
	case errors.Is(err, device.ErrBrandNotFound):
		(&apiError{404, "brand_not_found", "Brand not found."}).write(w)
	case errors.Is(err, device.ErrBrandExists):
		(&apiError{409, "brand_already_exists", "A brand with this name already exists."}).write(w)
	case errors.Is(err, device.ErrBrandInUse):
		(&apiError{409, "brand_in_use", "A brand referenced by an in-use device cannot be renamed."}).write(w)
	case errors.Is(err, device.ErrBrandReferenced):
		(&apiError{409, "brand_referenced", "An active device still references this brand."}).write(w)
	default:
		attributes := []any{"error_type", errorType(err), "request_id", r.Context().Value(requestIDKey{})}
		var databaseError interface{ SQLState() string }
		if errors.As(err, &databaseError) {
			attributes = append(attributes, "sql_state", databaseError.SQLState())
		}
		a.logger.ErrorContext(r.Context(), "API operation failed", attributes...)
		if errors.Is(err, device.ErrUnavailable) || errors.Is(err, context.DeadlineExceeded) {
			(&apiError{503, "database_unavailable", "Database is unavailable."}).write(w)
			return
		}
		(&apiError{500, "internal_error", "An internal error occurred."}).write(w)
	}
}

func errorType(err error) string { return fmt.Sprintf("%T", err) }
