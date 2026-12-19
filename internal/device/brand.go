package device

import (
	"errors"
	"fmt"
	"strings"
)

type Brand struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

var (
	ErrBrandNotFound   = errors.New("brand not found")
	ErrBrandExists     = errors.New("brand already exists")
	ErrBrandInUse      = errors.New("brand is referenced by an in-use device")
	ErrBrandReferenced = errors.New("brand is referenced by a device")
)

func NormalizeBrandName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !validLabel(name) {
		return "", fmt.Errorf("%w: name must contain 1 to 255 characters", ErrInvalid)
	}
	return name, nil
}
