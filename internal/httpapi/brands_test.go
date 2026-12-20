package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"devices-api/internal/device"
	"devices-api/internal/event"
	"devices-api/internal/postgres"
	"devices-api/internal/testdb"
)

func TestBrandREST(t *testing.T) {
	repo := postgres.New(testdb.Open(t))
	handler := New(device.NewService(repo, nil), nil, nil, slog.Default()).WithBrands(repo).Handler()
	check := func(method, path, body string, status int) (string, string) {
		t.Helper()
		rec := request(handler, method, path, body, "application/json")
		if rec.Code != status {
			t.Fatalf("%s %s: status %d, want %d: %s", method, path, rec.Code, status, rec.Body)
		}
		return rec.Body.String(), rec.Header().Get("Location")
	}
	if body, _ := check("GET", "/brands", "", 200); body != "[]\n" {
		t.Fatalf("empty list: %s", body)
	}
	body, path := check("POST", "/brands", `{"name":" Acme "}`, 201)
	var acme device.Brand
	if err := json.Unmarshal([]byte(body), &acme); err != nil || acme.ID < 1 || acme.Name != "Acme" || path == "" {
		t.Fatalf("created brand: %s, location %q, error %v", body, path, err)
	}
	check("POST", "/brands", `{"name":"Acme"}`, 409)
	check("POST", "/brands", `{"name":" "}`, 400)
	check("POST", "/brands", `{"name":"A","name":"B"}`, 400)
	check("GET", "/brands/0", "", 400)
	check("GET", path, "", 200)
	check("HEAD", path, "", 200)
	check("OPTIONS", path, "", 405)
	check("PUT", "/brands", `{"name":"Other"}`, 405)
	_, otherPath := check("POST", "/brands", `{"name":"Other"}`, 201)
	check("PATCH", path, `{"name":"Other"}`, 409)
	for _, method := range []string{"PUT", "PATCH"} {
		if body, _ := check(method, path, `{"name":" Acme "}`, 202); body != "" {
			t.Fatalf("%s same-name update body = %q, want empty", method, body)
		}
	}
	_, devicePath := check("POST", "/devices", `{"name":"Router","brand":"Acme","state":"available"}`, 201)
	check("PATCH", devicePath, `{"state":"in-use"}`, 200)
	for _, method := range []string{"PUT", "PATCH"} {
		body, _ := check(method, path, `{"name":"Renamed"}`, 409)
		if !strings.Contains(body, `"code":"brand_in_use"`) {
			t.Fatalf("%s brand conflict: %s", method, body)
		}
	}
	body, _ = check("GET", path, "", 200)
	var stillAcme device.Brand
	if err := json.Unmarshal([]byte(body), &stillAcme); err != nil || stillAcme != acme {
		t.Fatalf("brand changed after conflict: %s, error %v", body, err)
	}
	check("PATCH", devicePath, `{"state":"available"}`, 200)
	check("PUT", path, `{"name":"Renamed"}`, 200)
	check("PATCH", path, `{"name":"Updated"}`, 200)
	body, _ = check("GET", devicePath, "", 200)
	var linked deviceResponse
	if err := json.Unmarshal([]byte(body), &linked); err != nil || linked.Brand != "Updated" {
		t.Fatalf("linked device: %s, error %v", body, err)
	}
	check("DELETE", otherPath, "", 204)
	for _, mutation := range []struct{ method, path, body string }{
		{"PUT", devicePath, `{"name":"Switch","brand":"Other","state":"available"}`},
		{"PATCH", devicePath, `{"brand":"Unknown","state":"inactive"}`},
	} {
		body, _ := check(mutation.method, mutation.path, mutation.body, 422)
		if !strings.Contains(body, `"code":"unknown_device_brand"`) {
			t.Fatalf("unknown device brand: %s", body)
		}
	}
	// Only POST /devices creates a missing brand; the deleted name gets a new active record.
	_, recreatedDevice := check("POST", "/devices", `{"name":"Switch","brand":"Other","state":"available"}`, 201)
	check("DELETE", recreatedDevice, "", 204)
	check("DELETE", path, "", 409)
	check("DELETE", devicePath, "", 204)
	check("DELETE", path, "", 204)
	check("GET", path, "", 404)
	check("DELETE", otherPath, "", 404)
	check("GET", otherPath, "", 404)
	check("PATCH", otherPath, `{"name":"Missing"}`, 404)
}

func TestBrandMutationsNotifySSESubscribers(t *testing.T) {
	hub := event.NewHub(1, 8)
	repo := postgres.New(testdb.Open(t))
	api := New(device.NewService(repo, hub.Publish), hub, nil, slog.Default()).WithBrands(repo)
	handler := api.Handler()
	server := httptest.NewServer(handler)
	defer server.Close()
	defer hub.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	reader := subscribeToDeviceEvents(t, ctx, server)
	create := request(handler, "POST", "/brands", `{"name":"Acme"}`, "application/json")
	if create.Code != http.StatusCreated {
		t.Fatalf("create brand: %d %s", create.Code, create.Body)
	}
	path := create.Header().Get("Location")
	for _, mutation := range []struct {
		method, path, body string
		status             int
	}{
		{"POST", "/brands", `{"name":"Acme"}`, http.StatusConflict},
		{"PATCH", path, `{"name":" Acme "}`, http.StatusAccepted},
		{"PATCH", path, `{"name":"Renamed"}`, http.StatusOK},
		{"DELETE", path, "", http.StatusNoContent},
	} {
		response := request(handler, mutation.method, mutation.path, mutation.body, "application/json")
		if response.Code != mutation.status {
			t.Fatalf("%s %s: %d %s", mutation.method, mutation.path, response.Code, response.Body)
		}
	}
	recreated := request(handler, "POST", "/brands", `{"name":"Renamed"}`, "application/json")
	if recreated.Code != http.StatusCreated {
		t.Fatalf("recreate brand: %d %s", recreated.Code, recreated.Body)
	}
	createdDevice := request(handler, "POST", "/devices",
		`{"name":"Router","brand":"Renamed","state":"available"}`, "application/json")
	if createdDevice.Code != http.StatusCreated {
		t.Fatalf("create device: %d %s", createdDevice.Code, createdDevice.Body)
	}
	devicePath := createdDevice.Header().Get("Location")
	if rec := request(handler, "PATCH", devicePath, `{"name":"Router v2"}`, "application/json"); rec.Code != http.StatusOK {
		t.Fatalf("update device: %d %s", rec.Code, rec.Body)
	}
	if rec := request(handler, "PATCH", devicePath, `{"brand":"Missing"}`, "application/json"); rec.Code != 422 {
		t.Fatalf("update with unknown brand: %d %s", rec.Code, rec.Body)
	}
	for range 4 {
		for _, want := range []string{"event: brands.changed\n", "data: {}\n", "\n"} {
			if line, err := reader.ReadString('\n'); err != nil || line != want {
				t.Fatalf("brand event: got %q (%v), want %q", line, err, want)
			}
		}
	}
	// Verify the next queued event before closing the hub, which can discard queued frames.
	hub.Publish(device.StateChange{
		DeviceID:      "00000000-0000-4000-8000-000000000001",
		PreviousState: device.Available,
		NewState:      device.InUse,
	})
	for _, want := range []string{
		"event: device.state.changed\n",
		`data: {"deviceId":"00000000-0000-4000-8000-000000000001","previousState":"available","newState":"in-use"}` + "\n",
		"\n",
	} {
		if line, err := reader.ReadString('\n'); err != nil || line != want {
			t.Fatalf("event after brand mutations: got %q (%v), want %q", line, err, want)
		}
	}
	hub.Close()
	if extra, err := reader.ReadString('\n'); extra != "" || !errors.Is(err, io.EOF) {
		t.Fatalf("unexpected frame after brand mutations: %q (%v)", extra, err)
	}
}

func TestBrandSameNameUpdateIsNoOp(t *testing.T) {
	pool := testdb.Open(t)
	hub := event.NewHub(1, 16)
	defer hub.Close()
	repo := postgres.New(pool)
	handler := New(device.NewService(repo, hub.Publish), hub, nil, slog.Default()).WithBrands(repo).Handler()
	sub, err := hub.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	busy, err := repo.CreateBrand(ctx, "Busy")
	if err != nil {
		t.Fatal(err)
	}
	idle, err := repo.CreateBrand(ctx, "Idle")
	if err != nil {
		t.Fatal(err)
	}
	if rec := request(handler, "POST", "/devices", `{"name":"Router","brand":"Busy","state":"in-use"}`, "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create device: %d %s", rec.Code, rec.Body)
	}
	// xmin changes on any UPDATE, so it proves that no row version was written.
	snapshot := func(id int64) string {
		t.Helper()
		var row string
		if err := pool.QueryRow(ctx, "SELECT xmin::text || '/' || updated_at::text FROM brands WHERE id = $1", id).Scan(&row); err != nil {
			t.Fatal(err)
		}
		return row
	}
	before := map[int64]string{busy.ID: snapshot(busy.ID), idle.ID: snapshot(idle.ID)}
	for _, brand := range []device.Brand{busy, idle} {
		path := "/brands/" + strconv.FormatInt(brand.ID, 10)
		for _, method := range []string{"PUT", "PATCH"} {
			rec := request(handler, method, path, `{"name":" `+brand.Name+` "}`, "application/json")
			if rec.Code != http.StatusAccepted || rec.Body.Len() != 0 {
				t.Fatalf("%s %s: %d %q, want 202 with empty body", method, path, rec.Code, rec.Body)
			}
		}
		if got := snapshot(brand.ID); got != before[brand.ID] {
			t.Fatalf("%s changed on no-op: %s -> %s", brand.Name, before[brand.ID], got)
		}
	}
	for _, method := range []string{"PUT", "PATCH"} {
		rec := request(handler, method, "/brands/"+strconv.FormatInt(busy.ID, 10), `{"name":"Renamed"}`, "application/json")
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "brand_in_use") {
			t.Fatalf("%s rename of in-use brand: %d %s", method, rec.Code, rec.Body)
		}
	}
	if rec := request(handler, "DELETE", "/brands/"+strconv.FormatInt(idle.ID, 10), "", "application/json"); rec.Code != http.StatusNoContent {
		t.Fatalf("delete idle brand: %d", rec.Code)
	}
	for _, id := range []string{strconv.FormatInt(idle.ID, 10), "999999"} {
		for _, method := range []string{"PUT", "PATCH"} {
			if rec := request(handler, method, "/brands/"+id, `{"name":"Idle"}`, "application/json"); rec.Code != http.StatusNotFound {
				t.Fatalf("%s missing or deleted brand %s: %d", method, id, rec.Code)
			}
		}
	}
	if got := snapshot(busy.ID); got != before[busy.ID] {
		t.Fatalf("busy brand changed: %s -> %s", before[busy.ID], got)
	}
	// Only the successful delete may have published; no-ops, conflicts and 404s must not.
	if got := drainBrandEvents(t, sub); got != 1 {
		t.Fatalf("brands.changed events = %d, want 1 (delete only)", got)
	}
}

// drainBrandEvents returns the queued brand events and fails on any other event kind.
func drainBrandEvents(t *testing.T, sub event.Subscription) int {
	t.Helper()
	count := 0
	for {
		select {
		case e := <-sub.Events:
			if !e.BrandsChanged {
				t.Fatalf("unexpected device event: %+v", e)
			}
			count++
		default:
			return count
		}
	}
}
