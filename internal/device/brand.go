package device

import "errors"

type Brand struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

var (
	ErrUnknownDeviceBrand = errors.New("device brand must be an existing active brand")
	ErrBrandNotFound      = errors.New("brand not found")
	ErrBrandExists        = errors.New("brand already exists")
	ErrBrandInUse         = errors.New("brand is referenced by an in-use device")
	ErrBrandReferenced    = errors.New("brand is referenced by an active device")
)
