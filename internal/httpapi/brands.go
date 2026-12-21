package httpapi

import (
	"context"
	"net/http"
	"strconv"

	"devices-api/internal/device"
)

type BrandRepository interface {
	ListBrands(context.Context) ([]device.Brand, error)
	CreateBrand(context.Context, string) (device.Brand, error)
	GetBrand(context.Context, int64) (device.Brand, error)
	UpdateBrand(context.Context, int64, string) (device.Brand, bool, error)
	DeleteBrand(context.Context, int64) error
}

func (a *API) WithBrands(repo BrandRepository) *API {
	a.brands = repo
	return a
}

func (a *API) brandCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		brands, err := a.brands.ListBrands(r.Context())
		if err != nil {
			a.writeError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, brands)
	case http.MethodPost:
		name, bad := decodeBrandName(w, r)
		if bad != nil {
			bad.write(w)
			return
		}
		brand, err := a.brands.CreateBrand(r.Context(), name)
		if err != nil {
			a.writeError(w, r, err)
			return
		}
		a.publishBrandsChanged()
		w.Header().Set("Location", "/brands/"+strconv.FormatInt(brand.ID, 10))
		writeJSON(w, http.StatusCreated, brand)
	default:
		methodNotAllowed("GET, HEAD, POST")(w, r)
	}
}

func (a *API) brandItem(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		methodNotAllowed("DELETE, GET, HEAD, PATCH, PUT")(w, r)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		invalid("Brand ID must be a positive 64-bit integer.").write(w)
		return
	}

	var brand device.Brand
	var changed bool
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		brand, err = a.brands.GetBrand(r.Context(), id)
	case http.MethodPut, http.MethodPatch:
		name, bad := decodeBrandName(w, r)
		if bad != nil {
			bad.write(w)
			return
		}
		brand, changed, err = a.brands.UpdateBrand(r.Context(), id, name)
	case http.MethodDelete:
		err = a.brands.DeleteBrand(r.Context(), id)
		changed = err == nil
	}
	if err != nil {
		a.writeError(w, r, err)
		return
	}
	if changed {
		a.publishBrandsChanged()
	}
	if !changed && (r.Method == http.MethodPut || r.Method == http.MethodPatch) {
		// Renaming a brand to its current name is accepted without a write or event.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, brand)
}

func (a *API) publishBrandsChanged() {
	if a.hub != nil {
		a.hub.PublishBrandsChanged()
	}
}

func decodeBrandName(w http.ResponseWriter, r *http.Request) (string, *apiError) {
	values, bad := decodeStringFields(w, r, "name")
	if bad != nil {
		return "", bad
	}
	name, err := device.NormalizeLabel(values["name"])
	if err != nil {
		return "", invalid("Name must contain 1 to 255 characters.")
	}
	return name, nil
}
