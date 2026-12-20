package httpapi

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"devices-api/internal/device"

	"github.com/google/uuid"
)

func filterKey(options device.ListOptions) string {
	brands := slices.Clone(options.Brands)
	states := slices.Clone(options.States)
	slices.Sort(brands)
	slices.Sort(states)
	data, _ := json.Marshal(struct {
		Brands []string
		States []device.State
		Search string
	}{
		Brands: slices.Compact(brands),
		States: slices.Compact(states),
		Search: options.Search,
	})
	sum := sha256.Sum256(data)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func encodeCursor(options device.ListOptions, last device.Device) string {
	value := last.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + last.ID + "|" + filterKey(options)
	return base64.RawURLEncoding.EncodeToString([]byte(value))
}

func decodeCursor(raw string, options device.ListOptions) (*device.ListPosition, bool) {
	if len(raw) > 160 {
		return nil, false
	}
	value, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, false
	}
	parts := strings.Split(string(value), "|")
	if len(parts) != 3 || parts[2] != filterKey(options) {
		return nil, false
	}
	createdAt, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return nil, false
	}
	id, err := uuid.Parse(parts[1])
	if err != nil || id.String() != parts[1] {
		return nil, false
	}
	return &device.ListPosition{CreatedAt: createdAt, ID: id.String()}, true
}
