package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"
)

type requestIDKey struct{}

func (a *API) live(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]string{"status": "ok"})
}

func (a *API) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	if err := a.ping(ctx); err != nil {
		a.logger.WarnContext(ctx, "readiness check failed", "request_id", ctx.Value(requestIDKey{}), "error_type", errorType(err))
		(&apiError{503, "database_unavailable", "Database is unavailable."}).write(w)
		return
	}
	writeJSON(w, 200, map[string]string{"status": "ok"})
}

type loggedResponse struct {
	http.ResponseWriter
	status int
}

func (w *loggedResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *loggedResponse) WriteHeader(status int) {
	if w.status == 0 && status >= 200 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *loggedResponse) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(body)
}

func (a *API) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		id := uuid.NewString()
		w.Header().Set("X-Request-ID", id)
		logged := &loggedResponse{ResponseWriter: w}
		ctx := context.WithValue(r.Context(), requestIDKey{}, id)
		next.ServeHTTP(logged, r.WithContext(ctx))
		status := logged.status
		if status == 0 {
			status = http.StatusOK
		}
		a.logger.InfoContext(ctx, "request", "method", r.Method, "path", r.URL.Path,
			"status", status, "duration", time.Since(started), "request_id", id)
	})
}
