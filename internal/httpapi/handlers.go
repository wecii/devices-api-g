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
	demoTable demoTableReader
	brands    BrandRepository
	service   *device.Service
	hub       *event.Hub
	ping      func(context.Context) error
	logger    *slog.Logger
}

func New(service *device.Service, hub *event.Hub, ping func(context.Context) error, logger *slog.Logger) *API {
	return &API{service: service, hub: hub, ping: ping, logger: logger}
}

func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	a.registerDemo(mux)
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
	d, brandCreated, err := a.service.Create(r.Context(), changes)
	if err != nil {
		a.writeError(w, r, err)
		return
	}
	if brandCreated {
		a.publishBrandsChanged()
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
		case "brand", "state":
		case "limit", "cursor", "q":
			if len(values) != 1 {
				invalid("Limit, cursor and q can each appear only once.").write(w)
				return
			}
		default:
			invalid("Supported query parameters are brand, state, q, limit and cursor.").write(w)
			return
		}
		for _, value := range values {
			if value == "" || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
				invalid("Query parameters must have non-empty values.").write(w)
				return
			}
		}
	}
	options := device.ListOptions{
		Brands: query["brand"],
		States: make([]device.State, 0, len(query["state"])),
		Search: strings.TrimSpace(query.Get("q")),
		Limit:  20,
	}
	if query.Has("q") && (options.Search == "" || utf8.RuneCountInString(options.Search) > 255) {
		invalid("Search must contain 1 to 255 characters.").write(w)
		return
	}
	for _, value := range query["state"] {
		state := device.State(value)
		if !state.Valid() {
			invalid("Invalid state filter.").write(w)
			return
		}
		options.States = append(options.States, state)
	}
	if raw := query.Get("limit"); raw != "" {
		limit, err := strconv.ParseUint(raw, 10, 63)
		if err != nil || limit < 1 || limit > 100 {
			invalid("Limit must be an integer between 1 and 100.").write(w)
			return
		}
		options.Limit = int(limit)
	}
	if raw := query.Get("cursor"); raw != "" && raw != "start" {
		position, ok := decodeCursor(raw, options)
		if !ok {
			invalid("Invalid cursor or mismatched filters.").write(w)
			return
		}
		options.Before = position
	}

	limit := options.Limit
	options.Limit++ // Fetch one extra row to detect the next page.
	devices, err := a.service.List(r.Context(), options)
	if err != nil {
		a.writeError(w, r, err)
		return
	}
	var nextCursor string
	if len(devices) > limit {
		devices = devices[:limit]
		nextCursor = encodeCursor(options, devices[limit-1])
	}
	items := make([]deviceResponse, 0, len(devices))
	for _, d := range devices {
		items = append(items, response(d))
	}
	writeJSON(w, http.StatusOK, devicePageResponse{Items: items, Limit: limit, NextCursor: nextCursor})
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
	d, brandCreated, err := a.service.Update(r.Context(), id, changes)
	if err != nil {
		a.writeError(w, r, err)
		return
	}
	if brandCreated {
		a.publishBrandsChanged()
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
