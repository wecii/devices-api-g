package device

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

type State string

const (
	Available State = "available"
	InUse     State = "in-use"
	Inactive  State = "inactive"
)

func (s State) Valid() bool {
	return s == Available || s == InUse || s == Inactive
}

var (
	ErrInvalid     = errors.New("invalid input")
	ErrNotFound    = errors.New("device not found")
	ErrInUseUpdate = errors.New("name and brand cannot be changed while the device is in use")
	ErrInUseDelete = errors.New("a device in use cannot be deleted")
	ErrUnavailable = errors.New("database unavailable")
)

type Device struct {
	ID        string
	Name      string
	Brand     string
	State     State
	CreatedAt time.Time
}

type Changes struct {
	Name  *string
	Brand *string
	State *State
}

type ListOptions struct {
	Brands []string
	States []State
	Search string
	Limit  int
	Before *ListPosition
}

type ListPosition struct {
	CreatedAt time.Time
	ID        string
}

func (c Changes) apply(current Device) (Device, error) {
	candidate := current
	if c.Name != nil {
		candidate.Name = strings.TrimSpace(*c.Name)
	}
	if c.Brand != nil {
		candidate.Brand = strings.TrimSpace(*c.Brand)
	}
	if c.State != nil {
		candidate.State = *c.State
	}
	if !validLabel(candidate.Name) {
		return Device{}, fmt.Errorf("%w: name must contain 1 to 255 characters", ErrInvalid)
	}
	if !validLabel(candidate.Brand) {
		return Device{}, fmt.Errorf("%w: brand must contain 1 to 255 characters", ErrInvalid)
	}
	if !candidate.State.Valid() {
		return Device{}, fmt.Errorf("%w: state must be available, in-use or inactive", ErrInvalid)
	}
	if current.State == InUse && (current.Name != candidate.Name || current.Brand != candidate.Brand) {
		return Device{}, ErrInUseUpdate
	}
	return candidate, nil
}

func validLabel(value string) bool {
	return value != "" && utf8.ValidString(value) && !strings.ContainsRune(value, 0) && utf8.RuneCountInString(value) <= 255
}

func NormalizeLabel(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !validLabel(name) {
		return "", fmt.Errorf("%w: name must contain 1 to 255 characters", ErrInvalid)
	}
	return name, nil
}
