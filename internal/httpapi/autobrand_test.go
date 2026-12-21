package httpapi

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"

	"devices-api/internal/device"
	"devices-api/internal/event"
	"devices-api/internal/postgres"
	"devices-api/internal/testdb"

	"github.com/jackc/pgx/v5/pgxpool"
)

func countRows(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDeviceCreateCreatesMissingBrand(t *testing.T) {
	pool := testdb.Open(t)
	hub := event.NewHub(1, 64)
	defer hub.Close()
	repo := postgres.New(pool)
	handler := New(device.NewService(repo, hub.Publish), hub, nil, slog.Default()).WithBrands(repo).Handler()
	sub, err := hub.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()
	post := func(path, method, body string, status int) {
		t.Helper()
		if rec := request(handler, method, path, body, "application/json"); rec.Code != status {
			t.Fatalf("%s %s %s: %d, want %d: %s", method, path, body, rec.Code, status, rec.Body)
		}
	}
	activeBrands := func(name string) int {
		return countRows(t, pool, "SELECT count(*) FROM brands WHERE name = $1 AND deleted_at IS NULL", name)
	}

	// Existing brand: reused, no event.
	post("/brands", "POST", `{"name":"Acme"}`, 201)
	if got := drainBrandEvents(t, sub); got != 1 {
		t.Fatalf("setup events = %d", got)
	}
	post("/devices", "POST", `{"name":"Router","brand":" Acme ","state":"available"}`, 201)
	if got, events := activeBrands("Acme"), drainBrandEvents(t, sub); got != 1 || events != 0 {
		t.Fatalf("existing brand: active = %d, events = %d", got, events)
	}

	// Unknown brand: created once, one event, listed by GET /brands.
	post("/devices", "POST", `{"name":"Router","brand":" NewCo ","state":"available"}`, 201)
	if got, events := activeBrands("NewCo"), drainBrandEvents(t, sub); got != 1 || events != 1 {
		t.Fatalf("unknown brand: active = %d, events = %d", got, events)
	}
	if rec := request(handler, "GET", "/brands", "", "application/json"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"NewCo"`) {
		t.Fatalf("GET /brands: %d %s", rec.Code, rec.Body)
	}

	// Invalid input never reaches the database.
	for _, body := range []string{
		`{"name":"","brand":"Ghost","state":"available"}`,
		`{"name":"Router","brand":"Ghost","state":"broken"}`,
		`{"name":"Router","brand":"Ghost"}`,
		`{"name":"Router","brand":" ","state":"available"}`,
	} {
		post("/devices", "POST", body, 400)
	}
	if got, events := activeBrands("Ghost"), drainBrandEvents(t, sub); got != 0 || events != 0 {
		t.Fatalf("invalid input: Ghost brands = %d, events = %d", got, events)
	}

	// PUT creates the brand, PATCH reuses it, and in-use updates cannot create brands.
	location := request(handler, "POST", "/devices", `{"name":"Switch","brand":"Acme","state":"available"}`, "application/json").Header().Get("Location")
	post(location, "PUT", `{"name":"Switch","brand":"Ghost","state":"available"}`, 200)
	post(location, "PATCH", `{"brand":"Ghost"}`, 200)
	if got, events := activeBrands("Ghost"), drainBrandEvents(t, sub); got != 1 || events != 1 {
		t.Fatalf("update with new brand: Ghost brands = %d, events = %d", got, events)
	}
	used := request(handler, "POST", "/devices", `{"name":"Used","brand":"Acme","state":"in-use"}`, "application/json").Header().Get("Location")
	post(used, "PATCH", `{"brand":"Denied","state":"available"}`, 409)
	if got, events := activeBrands("Denied"), drainBrandEvents(t, sub); got != 0 || events != 0 {
		t.Fatalf("rejected update: Denied brands = %d, events = %d", got, events)
	}

	// A soft-deleted brand is never resurrected.
	var oldID int64
	if err := pool.QueryRow(t.Context(), "SELECT id FROM brands WHERE name = 'NewCo'").Scan(&oldID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), "UPDATE devices SET deleted_at = now() WHERE brand_id = $1", oldID); err != nil {
		t.Fatal(err)
	}
	post(fmt.Sprintf("/brands/%d", oldID), "DELETE", "", 204)
	drainBrandEvents(t, sub)
	post("/devices", "POST", `{"name":"Router","brand":"NewCo","state":"available"}`, 201)
	var newID int64
	if err := pool.QueryRow(t.Context(), "SELECT id FROM brands WHERE name = 'NewCo' AND deleted_at IS NULL").Scan(&newID); err != nil {
		t.Fatal(err)
	}
	total := countRows(t, pool, "SELECT count(*) FROM brands WHERE name = 'NewCo'")
	if newID == oldID || total != 2 || drainBrandEvents(t, sub) != 1 {
		t.Fatalf("recreated brand: old %d, new %d, rows %d", oldID, newID, total)
	}
}

func TestConcurrentDeviceCreatesShareOneNewBrand(t *testing.T) {
	testConcurrentDeviceWritesShareOneNewBrand(t, false)
}

func TestConcurrentDeviceUpdatesShareOneNewBrand(t *testing.T) {
	testConcurrentDeviceWritesShareOneNewBrand(t, true)
}

func testConcurrentDeviceWritesShareOneNewBrand(t *testing.T, update bool) {
	t.Helper()
	pool := testdb.Open(t)
	hub := event.NewHub(1, 64)
	defer hub.Close()
	repo := postgres.New(pool)
	handler := New(device.NewService(repo, hub.Publish), hub, nil, slog.Default()).WithBrands(repo).Handler()
	sub, err := hub.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()

	const requests = 16
	method, wantStatus := http.MethodPost, http.StatusCreated
	var paths [requests]string
	for i := range paths {
		paths[i] = "/devices"
		if update {
			rec := request(handler, "POST", "/devices", `{"name":"Router","brand":"Acme","state":"available"}`, "application/json")
			if rec.Code != http.StatusCreated {
				t.Fatalf("setup create: %d %s", rec.Code, rec.Body)
			}
			paths[i] = rec.Header().Get("Location")
		}
	}
	if update {
		method, wantStatus = http.MethodPatch, http.StatusOK
		drainBrandEvents(t, sub)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	statuses := make(chan int, requests)
	for i := range requests {
		wg.Go(func() {
			<-start
			body := fmt.Sprintf(`{"name":"Router %d","brand":"Burst","state":"available"}`, i)
			statuses <- request(handler, method, paths[i], body, "application/json").Code
		})
	}
	close(start)
	wg.Wait()
	close(statuses)
	for status := range statuses {
		if status != wantStatus {
			t.Fatalf("concurrent %s status = %d", method, status)
		}
	}
	active := countRows(t, pool, "SELECT count(*) FROM brands WHERE name = 'Burst' AND deleted_at IS NULL")
	devices := countRows(t, pool, "SELECT count(*) FROM devices d JOIN brands b ON b.id = d.brand_id WHERE b.name = 'Burst' AND b.deleted_at IS NULL")
	if events := drainBrandEvents(t, sub); active != 1 || devices != requests || events != 1 {
		t.Fatalf("active brands = %d, devices = %d, brands.changed events = %d", active, devices, events)
	}
}

func TestDeviceWriteCommitFailureRollsBackBrandAndEmitsNoEvent(t *testing.T) {
	pool := testdb.Open(t)
	// Fail at COMMIT, after both the brand insert and INSERT ... RETURNING succeeded.
	_, err := pool.Exec(t.Context(), `
		CREATE FUNCTION reject_device_create() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.name = 'Rejected router' THEN RAISE EXCEPTION 'test commit failure'; END IF;
			RETURN NEW;
		END; $$;
		CREATE CONSTRAINT TRIGGER reject_device_create AFTER INSERT OR UPDATE ON devices
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_device_create();
	`)
	if err != nil {
		t.Fatal(err)
	}
	hub := event.NewHub(1, 8)
	defer hub.Close()
	sub, err := hub.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()
	repo := postgres.New(pool)
	handler := New(device.NewService(repo, hub.Publish), hub, nil, slog.Default()).WithBrands(repo).Handler()
	rec := request(handler, "POST", "/devices", `{"name":"Rejected router","brand":"NewCo","state":"available"}`, "application/json")
	if rec.Code != http.StatusInternalServerError || rec.Header().Get("Location") != "" {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	brands := countRows(t, pool, "SELECT count(*) FROM brands")
	devices := countRows(t, pool, "SELECT count(*) FROM devices")
	if events := drainBrandEvents(t, sub); brands != 0 || devices != 0 || events != 0 {
		t.Fatalf("after failed commit: brands = %d, devices = %d, events = %d", brands, devices, events)
	}

	rec = request(handler, "POST", "/devices", `{"name":"Router","brand":"NewCo","state":"available"}`, "application/json")
	if rec.Code != http.StatusCreated {
		t.Fatalf("retry status = %d: %s", rec.Code, rec.Body)
	}
	if events := drainBrandEvents(t, sub); events != 1 {
		t.Fatalf("events after successful retry = %d, want 1", events)
	}
	path := rec.Header().Get("Location")
	rec = request(handler, "PATCH", path, `{"name":"Rejected router","brand":"RolledBack","state":"in-use"}`, "application/json")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("patch status = %d: %s", rec.Code, rec.Body)
	}
	if brands := countRows(t, pool, "SELECT count(*) FROM brands WHERE name = 'RolledBack'"); brands != 0 {
		t.Fatalf("brands after failed update commit = %d", brands)
	}
	rec = request(handler, "GET", path, "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"brand":"NewCo","state":"available"`) {
		t.Fatalf("device after failed update commit: %d %s", rec.Code, rec.Body)
	}
	if events := drainBrandEvents(t, sub); events != 0 {
		t.Fatalf("events after failed update commit = %d", events)
	}

}
