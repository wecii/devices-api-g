package httpapi

import (
	"encoding/json"
	"log/slog"
	"testing"

	"devices-api/internal/device"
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
