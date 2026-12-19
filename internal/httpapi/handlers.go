package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"devices-api/internal/device"
	"devices-api/internal/event"

	"github.com/google/uuid"
)

type API struct {
	brands  BrandRepository
	service *device.Service
	hub     *event.Hub
	ping    func(context.Context) error
	logger  *slog.Logger
}

func New(service *device.Service, hub *event.Hub, ping func(context.Context) error, logger *slog.Logger) *API {
	return &API{service: service, hub: hub, ping: ping, logger: logger}
}

func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	registerDemo(mux)
	if a.brands != nil {
		mux.HandleFunc("/brands", a.normal(a.brandCollection))
		mux.HandleFunc("/brands/{id}", a.normal(a.brandItem))
	}
	if a.hub != nil {
		mux.HandleFunc("/devices/events", a.events)
	}
	mux.HandleFunc("/devices", a.normal(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			a.list(w, r)
		case http.MethodPost:
			a.create(w, r)
		default:
			methodNotAllowed("GET, HEAD, POST")(w, r)
		}
	}))
	mux.HandleFunc("/devices/{id}", a.normal(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			a.get(w, r)
		case http.MethodPut, http.MethodPatch:
			a.update(w, r)
		case http.MethodDelete:
			a.delete(w, r)
		default:
			methodNotAllowed("DELETE, GET, HEAD, PATCH, PUT")(w, r)
		}
	}))
	for path, handler := range map[string]http.HandlerFunc{"/health/live": a.live, "/health/ready": a.ready} {
		mux.HandleFunc(path, a.normal(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				handler(w, r)
				return
			}
			methodNotAllowed("GET, HEAD")(w, r)
		}))
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		(&apiError{404, "route_not_found", "Route not found."}).write(w)
	})
	return a.logRequests(mux)
}

func methodNotAllowed(allow string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Allow", allow)
		(&apiError{405, "method_not_allowed", "Method not allowed."}).write(w)
	}
}

func (a *API) normal(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		rc := http.NewResponseController(w)
		a.checkDeadline(ctx, "set read deadline", rc.SetReadDeadline(time.Now().Add(5*time.Second)))
		defer func() {
			a.checkDeadline(ctx, "clear read deadline", rc.SetReadDeadline(time.Time{}))
		}()
		a.checkDeadline(ctx, "set write deadline", rc.SetWriteDeadline(time.Now().Add(7*time.Second)))
		defer func() {
			a.checkDeadline(ctx, "clear write deadline", rc.SetWriteDeadline(time.Time{}))
		}()
		next(w, r.WithContext(ctx))
	}
}

func (a *API) checkDeadline(ctx context.Context, operation string, err error) {
	if err != nil && !errors.Is(err, http.ErrNotSupported) {
		a.logger.WarnContext(ctx, "HTTP deadline operation failed", "operation", operation, "error", err)
	}
}

func (a *API) create(w http.ResponseWriter, r *http.Request) {
	changes, bad := decodeChanges(w, r, true)
	if bad != nil {
		bad.write(w)
		return
	}
	d, err := a.service.Create(r.Context(), changes)
	if err != nil {
		a.writeError(w, r, err)
		return
	}
	w.Header().Set("Location", "/devices/"+d.ID)
	writeJSON(w, 201, response(d))
}

func deviceID(w http.ResponseWriter, r *http.Request) (string, bool) {
	raw := r.PathValue("id")
	id, err := uuid.Parse(raw)
	if err != nil || len(raw) != 36 {
		invalid("Device ID must be a UUID.").write(w)
		return "", false
	}
	return id.String(), true
}

func (a *API) get(w http.ResponseWriter, r *http.Request) {
	id, ok := deviceID(w, r)
	if !ok {
		return
	}
	d, err := a.service.Get(r.Context(), id)
	if err != nil {
		a.writeError(w, r, err)
		return
	}
	writeJSON(w, 200, response(d))
}

func (a *API) list(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		invalid("Malformed query string.").write(w)
		return
	}
	for key, values := range query {
		switch key {
		case "brand", "state", "limit", "offset":
		default:
			invalid("Supported query parameters are brand, state, limit and offset.").write(w)
			return
		}
		if len(values) != 1 || values[0] == "" || !utf8.ValidString(values[0]) || strings.ContainsRune(values[0], 0) {
			invalid("Query parameters must have a single non-empty value.").write(w)
			return
		}
	}
	options := device.ListOptions{Brand: query.Get("brand"), State: device.State(query.Get("state")), Limit: 20}
	if options.State != "" && !options.State.Valid() {
		invalid("Invalid state filter.").write(w)
		return
	}
	if raw := query.Get("limit"); raw != "" {
		limit, err := strconv.ParseUint(raw, 10, 63)
		if err != nil || limit < 1 || limit > 100 {
			invalid("Limit must be an integer between 1 and 100.").write(w)
			return
		}
		options.Limit = int(limit)
	}
	if raw := query.Get("offset"); raw != "" {
		offset, err := strconv.ParseUint(raw, 10, 63)
		if err != nil {
			invalid("Offset must be a non-negative 64-bit integer.").write(w)
			return
		}
		options.Offset = int64(offset)
	}

	page, err := a.service.List(r.Context(), options)
	if err != nil {
		a.writeError(w, r, err)
		return
	}
	items := make([]deviceResponse, 0, len(page.Items))
	for _, d := range page.Items {
		items = append(items, response(d))
	}
	writeJSON(w, 200, devicePageResponse{Items: items, Total: page.Total, Limit: options.Limit, Offset: options.Offset})
}

func (a *API) update(w http.ResponseWriter, r *http.Request) {
	id, ok := deviceID(w, r)
	if !ok {
		return
	}
	changes, bad := decodeChanges(w, r, r.Method == http.MethodPut)
	if bad != nil {
		bad.write(w)
		return
	}
	d, err := a.service.Update(r.Context(), id, changes)
	if err != nil {
		a.writeError(w, r, err)
		return
	}
	writeJSON(w, 200, response(d))
}

func (a *API) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := deviceID(w, r)
	if !ok {
		return
	}
	if err := a.service.Delete(r.Context(), id); err != nil {
		a.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
