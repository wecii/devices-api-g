package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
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
	check("DELETE", path, "", 409)
	check("DELETE", devicePath, "", 204)
	check("DELETE", path, "", 409)
	check("DELETE", otherPath, "", 204)
	check("DELETE", otherPath, "", 404)
	check("GET", otherPath, "", 404)
	check("PATCH", otherPath, `{"name":"Missing"}`, 404)
}

func TestBrandMutationsNotifySSESubscribers(t *testing.T) {
	repo := postgres.New(testdb.Open(t))
	hub := event.NewHub(1, 8)
	api := New(nil, hub, nil, slog.Default()).WithBrands(repo)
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
		{"PATCH", path, `{"name":"Renamed"}`, http.StatusOK},
		{"DELETE", path, "", http.StatusNoContent},
	} {
		response := request(handler, mutation.method, mutation.path, mutation.body, "application/json")
		if response.Code != mutation.status {
			t.Fatalf("%s %s: %d %s", mutation.method, mutation.path, response.Code, response.Body)
		}
	}
	for range 3 {
		for _, want := range []string{"event: brands.changed\n", "data: {}\n", "\n"} {
			if line, err := reader.ReadString('\n'); err != nil || line != want {
				t.Fatalf("brand event: got %q (%v), want %q", line, err, want)
			}
		}
	}
	hub.Close()
	if extra, err := reader.ReadString('\n'); extra != "" || !errors.Is(err, io.EOF) {
		t.Fatalf("unexpected frame after brand mutations: %q (%v)", extra, err)
	}
}
