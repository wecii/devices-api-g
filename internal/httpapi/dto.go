package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"time"
	"unicode/utf8"

	"devices-api/internal/device"
)

type deviceResponse struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Brand     string       `json:"brand"`
	State     device.State `json:"state"`
	CreatedAt time.Time    `json:"createdAt"`
}

type devicePageResponse struct {
	Items      []deviceResponse `json:"items"`
	Limit      int              `json:"limit"`
	NextCursor string           `json:"nextCursor,omitempty"`
}

func response(d device.Device) deviceResponse {
	return deviceResponse{d.ID, d.Name, d.Brand, d.State, d.CreatedAt.UTC()}
}

func decodeChanges(w http.ResponseWriter, r *http.Request, full bool) (device.Changes, *apiError) {
	var changes device.Changes
	values, bad := decodeStringFields(w, r, "name", "brand", "state")
	if bad != nil {
		return changes, bad
	}
	if full && len(values) != 3 {
		return changes, invalid("Name, brand and state are required.")
	}
	if len(values) == 0 {
		return changes, invalid("At least one mutable field is required.")
	}
	if value, ok := values["name"]; ok {
		name, err := device.NormalizeLabel(value)
		if err != nil {
			return changes, invalid("Name must contain 1 to 255 characters.")
		}
		changes.Name = &name
	}
	if value, ok := values["brand"]; ok {
		brand, err := device.NormalizeLabel(value)
		if err != nil {
			return changes, invalid("Brand must contain 1 to 255 characters.")
		}
		changes.Brand = &brand
	}
	if value, ok := values["state"]; ok {
		state := device.State(value)
		if !state.Valid() {
			return changes, invalid("State must be available, in-use or inactive.")
		}
		changes.State = &state
	}
	return changes, nil
}

func decodeStringFields(w http.ResponseWriter, r *http.Request, fields ...string) (map[string]string, *apiError) {
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		return nil, &apiError{415, "unsupported_media_type", "Content-Type must be application/json."}
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return nil, &apiError{413, "body_too_large", "Request body exceeds 16 KiB."}
	}
	if err != nil || !utf8.Valid(data) {
		return nil, invalid("Request body must be valid UTF-8 JSON.")
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, invalid("Request body must be a JSON object.")
	}
	values := make(map[string]string, len(fields))
	for decoder.More() {
		token, err := decoder.Token()
		field, ok := token.(string)
		if err != nil || !ok {
			return nil, invalid("Invalid JSON object field.")
		}
		if _, exists := values[field]; exists {
			return nil, invalid("Duplicate JSON fields are forbidden.")
		}
		var value *string
		if err := decoder.Decode(&value); err != nil || value == nil {
			return nil, invalid(fmt.Sprintf("Field %q must be a non-null string.", field))
		}
		if !slices.Contains(fields, field) {
			return nil, invalid(fmt.Sprintf("Unknown or immutable field %q.", field))
		}
		values[field] = *value
	}
	if _, err := decoder.Token(); err != nil {
		return nil, invalid("Invalid JSON object.")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, invalid("Request body must contain one JSON object.")
	}
	return values, nil
}
