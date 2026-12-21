package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"devices-api/internal/device"
	"devices-api/internal/postgres"
	"devices-api/internal/testdb"

	"github.com/google/uuid"
)

func request(handler http.Handler, method, path, body, contentType string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestInvalidRequests(t *testing.T) {
	handler := New(nil, nil, nil, slog.Default()).WithBrands(postgres.New(nil)).Handler()
	path := "/devices/" + uuid.NewString()
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"POST", "/devices", "", 400},
		{"POST", "/devices", `{"name":"Router"}`, 400},
		{"POST", "/devices", `{"id":"x","name":"Router","brand":"Acme","state":"available"}`, 400},
		{"POST", "/devices", `{"name":`, 400},
		{"POST", "/devices", `{"name":"Router","brand":"Acme","state":"available"} {}`, 400},
		{"POST", "/devices", `{}` + strings.Repeat(" ", 16<<10), 413},
		{"PUT", path, `{"name":"Router"}`, 400},
		{"PATCH", path, `{}`, 400},
		{"PATCH", path, `{"brand":null}`, 400},
		{"PATCH", path, `{"brand":7}`, 400},
		{"PATCH", path, `{"brand":"Acme","brand":"Other"}`, 400},
		{"PATCH", path, `{"createdAt":"2026-01-01T00:00:00Z"}`, 400},
		{"PATCH", path, `{"serialNumber":"1"}`, 400},
		{"GET", "/devices/wrong", "", 400},
		{"GET", "/devices?state=bad", "", 400},
		{"GET", "/devices?brand=", "", 400},
		{"GET", "/devices?brand=a&brand=", "", 400},
		{"GET", "/devices?state=available&state=unknown", "", 400},
		{"GET", "/devices?unknown=1", "", 400},
		{"GET", "/devices?brand=%00", "", 400},
		{"GET", "/devices?limit=0", "", 400},
		{"GET", "/devices?limit=101", "", 400},
		{"GET", "/devices?limit=-1", "", 400},
		{"GET", "/devices?limit=1.5", "", 400},
		{"GET", "/devices?limit=", "", 400},
		{"GET", "/devices?limit=1&limit=2", "", 400},
		{"GET", "/devices?offset=0", "", 400},
		{"GET", "/devices?q=", "", 400},
		{"GET", "/devices?q=+", "", 400},
		{"GET", "/devices?q=one&q=two", "", 400},
		{"GET", "/devices?q=" + strings.Repeat("x", 256), "", 400},
		{"PATCH", path, `{"state":"unknown"}`, 400},
		{"PATCH", path, `{"name":"   "}`, 400},
		{"PATCH", path, `{"brand":"bad\u0000brand"}`, 400},
		{"POST", "/devices", `[]`, 400},
		{"POST", "/devices", `{"name":"Router","brand":"Acme","state":"available"` + string([]byte{255}) + "}", 400},
		{"GET", "/devices?q=%zz", "", 400},
		{"GET", "/devices?q=%FF", "", 400},
		{"GET", "/devices?cursor=", "", 400},
		{"GET", "/devices?cursor=start&cursor=start", "", 400},
		{"GET", "/devices?cursor=invalid", "", 400},
		{"GET", "/brands/9223372036854775808", "", 400},
		{"DELETE", "/brands/-1", "", 400},
		{"PATCH", "/brands/1", `{"name":null}`, 400},
		{"PUT", "/brands/1", `{"name":"Acme","id":1}`, 400},
		{"POST", "/brands", `{"name":""}`, 400},
		{"POST", "/brands", `{"name":"` + strings.Repeat("é", 256) + `"}`, 400},
		{"POST", "/brands", `{"name":"Acme"}` + strings.Repeat(" ", 16<<10), 413},
		{"DELETE", "/brands", "", 405},
		{"POST", "/brands/1", "{}", 405},
		{"GET", "/unknown", "", 404},
		{"OPTIONS", path, "", 405},
	} {
		t.Run(tc.method+" "+tc.path+" "+http.StatusText(tc.status), func(t *testing.T) {
			rec := request(handler, tc.method, tc.path, tc.body, "application/json")
			if rec.Code != tc.status || !json.Valid(rec.Body.Bytes()) {
				t.Fatalf("got %d %s, want %d and JSON", rec.Code, rec.Body, tc.status)
			}
			var payload struct {
				Error struct {
					Code    string
					Message string
				}
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil ||
				payload.Error.Code == "" || payload.Error.Message == "" {
				t.Fatalf("expected structured error, got %s", rec.Body)
			}
			if tc.status == 400 && payload.Error.Code != "invalid_input" {
				t.Fatalf("unexpected validation error: %s", rec.Body)
			}
			if tc.status == 405 && rec.Header().Get("Allow") == "" {
				t.Fatal("missing Allow header")
			}
		})
	}
	for _, path := range []string{"/devices", "/brands"} {
		for _, mediaType := range []string{"", "text/plain", "application/json; ="} {
			if rec := request(handler, "POST", path, "{}", mediaType); rec.Code != 415 {
				t.Fatalf("POST %s with %q: got %d, want 415", path, mediaType, rec.Code)
			}
		}
	}
}

func TestDeviceREST(t *testing.T) {
	pool := testdb.Open(t)
	testdb.SeedBrands(t, pool, "Acme", "acme", "Other")
	handler := New(device.NewService(postgres.New(pool), nil), nil, nil, slog.Default()).Handler()
	check := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		rec := request(handler, method, path, body, "application/json; charset=utf-8")
		if rec.Code != status {
			t.Fatalf("%s %s: got %d %s, want %d", method, path, rec.Code, rec.Body, status)
		}
		return rec
	}
	read := func(rec *httptest.ResponseRecorder) deviceResponse {
		t.Helper()
		var d deviceResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	if empty := check("GET", "/devices", "", 200).Body.String(); strings.TrimSpace(empty) != `{"items":[],"limit":20}` {
		t.Fatalf("empty list = %s", empty)
	}
	check("POST", "/devices", `{"name":" ","brand":"Acme","state":"available"}`, 400)
	check("POST", "/devices", `{"name":"Router","brand":"Acme","state":"invalid"}`, 400)
	const validCreate = `{"name":" Router ","brand":"Acme","state":"available"}`
	maxBody := validCreate + strings.Repeat(" ", (16<<10)-len(validCreate))
	rec := check("POST", "/devices", maxBody, 201)
	created := read(rec)
	if _, err := uuid.Parse(created.ID); err != nil || created.Name != "Router" || created.CreatedAt.IsZero() || !strings.Contains(rec.Body.String(), "Z\"") {
		t.Fatalf("invalid creation response: %s", rec.Body)
	}
	path := rec.Header().Get("Location")
	if path != "/devices/"+created.ID || read(check("GET", path, "", 200)) != created {
		t.Fatalf("invalid Location or stored device: %q", path)
	}
	other := read(check("POST", "/devices", `{"name":"Switch","brand":"acme","state":"inactive"}`, 201))
	patched := read(check("PATCH", path, `{"name":"Router B"}`, 200))
	if patched.Name != "Router B" || patched.Brand != created.Brand || patched.State != created.State || patched.CreatedAt != created.CreatedAt {
		t.Fatalf("PATCH lost data: %+v", patched)
	}
	inUse := read(check("PUT", path, `{"name":"Router C","brand":"Acme","state":"in-use"}`, 200))
	check("PATCH", path, `{"brand":"Acme"}`, 200)
	check("PATCH", path, `{"name":"Denied"}`, 409)
	check("PATCH", path, `{"state":"available","brand":"Denied"}`, 409)
	check("DELETE", path, "", 409)
	if got := read(check("GET", path, "", 200)); got != inUse || got.CreatedAt != created.CreatedAt {
		t.Fatalf("conflict changed stored device: %+v", got)
	}
	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"", []string{other.ID, created.ID}},
		{"?brand=Acme", []string{created.ID}},
		{"?state=inactive", []string{other.ID}},
		{"?brand=acme&state=in-use", []string{}},
		{"?brand=Acme&state=in-use", []string{created.ID}},
	} {
		rec := check("GET", "/devices"+tc.query, "", 200)
		page := readPage(t, rec, 20)
		if len(page.Items) != len(tc.want) {
			t.Fatalf("filter %q: got %d items, want %d", tc.query, len(page.Items), len(tc.want))
		}
		for i, item := range page.Items {
			if item.ID != tc.want[i] {
				t.Fatalf("filter %q: item %d was %s, want %s", tc.query, i, item.ID, tc.want[i])
			}
		}
	}
	check("PATCH", path, `{"state":"inactive"}`, 200)
	if rec := check("DELETE", path, "", 204); rec.Body.Len() != 0 {
		t.Fatal("204 response had a body")
	}
	check("GET", path, "", 404)
	check("PUT", path, `{"name":"Router","brand":"Acme","state":"available"}`, 404)
	check("PATCH", path, `{"name":"Router"}`, 404)
	check("DELETE", path, "", 404)
	if page := readPage(t, check("GET", "/devices?brand=Acme", "", 200), 20); len(page.Items) != 0 {
		t.Fatalf("deleted device in filtered results: %+v", page)
	}
	if page := readPage(t, check("GET", "/devices", "", 200), 20); len(page.Items) != 1 {
		t.Fatalf("unexpected remaining devices: %+v", page)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var deletedAt, createdAt time.Time
	var name, brand string
	var state device.State
	err := pool.QueryRow(ctx, "SELECT d.name, b.name, d.state, d.created_at, d.deleted_at FROM devices d JOIN brands b ON b.id = d.brand_id WHERE d.id = $1", created.ID).
		Scan(&name, &brand, &state, &createdAt, &deletedAt)
	if err != nil || !createdAt.Equal(created.CreatedAt) || deletedAt.Before(createdAt) ||
		name != inUse.Name || brand != inUse.Brand || state != device.Inactive {
		t.Fatalf("soft-deleted row: %q %q %q created %v deleted %v, err %v", name, brand, state, createdAt, deletedAt, err)
	}
}

func readPage(t *testing.T, rec *httptest.ResponseRecorder, limit int) devicePageResponse {
	t.Helper()
	var page devicePageResponse
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &page) != nil || page.Items == nil ||
		page.Limit != limit {
		t.Fatalf("GET page: %d %s, want limit=%d", rec.Code, rec.Body, limit)
	}
	return page
}

func TestDevicePagination(t *testing.T) {
	pool := testdb.Open(t)
	handler := New(device.NewService(postgres.New(pool), nil), nil, nil, slog.Default()).Handler()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx, "INSERT INTO brands (name) VALUES ('Acme'), ('Other')"); err != nil {
		t.Fatal(err)
	}
	// ID 1 has the newest timestamp. The remaining rows share a timestamp.
	_, err := pool.Exec(ctx, `
		INSERT INTO devices (id, name, brand_id, state, created_at, deleted_at)
		SELECT ('00000000-0000-4000-8000-' || lpad(n::text, 12, '0'))::uuid, 'Router',
		       b.id,
		       (CASE WHEN n = 22 THEN 'inactive' ELSE 'available' END)::device_state,
		       CASE WHEN n = 1 THEN TIMESTAMPTZ '2026-01-02 00:00:00Z' ELSE TIMESTAMPTZ '2026-01-01 00:00:00Z' END,
		       CASE WHEN n = 24 THEN TIMESTAMPTZ '2026-01-03 00:00:00Z' END
		FROM generate_series(1, 24) AS n
		JOIN brands b ON b.name = CASE WHEN n = 23 THEN 'Other' ELSE 'Acme' END`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query string
		limit int
		ids   []int
	}{
		{"", 20, []int{1, 23, 22, 21, 20, 19, 18, 17, 16, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5}},
		{"?state=available&limit=2", 2, []int{1, 23}},
		{"?brand=Acme&state=available&limit=2", 2, []int{1, 21}},
		{"?brand=Other&brand=Acme&state=inactive&state=available&limit=2", 2, []int{1, 23}},
		{"?brand=Other&brand=Missing&state=inactive&state=available", 20, []int{23}},
		{"?brand=Other&brand=Other&state=inactive&state=in-use", 20, nil},
		{"?limit=2", 2, []int{1, 23}},
		{"?q=ROUTER+other", 20, []int{23}},
		{"?q=Other", 20, []int{23}},
		{"?q=router+missing", 20, nil},
		{"?q=rout", 20, nil},
		{"?q=router+acme&state=inactive", 20, []int{22}},
		{"?q=router+acme&brand=Other", 20, nil},
	} {
		t.Run(tc.query, func(t *testing.T) {
			page := readPage(t, request(handler, "GET", "/devices"+tc.query, "", ""), tc.limit)
			if tc.query == "" && page.NextCursor == "" {
				t.Fatal("default first page did not include a continuation cursor")
			}
			if len(page.Items) != len(tc.ids) {
				t.Fatalf("got %d items, want %d", len(page.Items), len(tc.ids))
			}
			for index, id := range tc.ids {
				want := fmt.Sprintf("00000000-0000-4000-8000-%012d", id)
				if page.Items[index].ID != want {
					t.Fatalf("item %d: got %s, want %s", index, page.Items[index].ID, want)
				}
			}
		})
	}

	t.Run("cursor pages with tied timestamps and inserts", func(t *testing.T) {
		const acmeAvailable = "/devices?brand=Acme&state=available&q=router&limit=2&cursor="
		readCursorPage := func(path string, wantIDs ...int) devicePageResponse {
			t.Helper()
			rec := request(handler, "GET", path, "", "")
			var page devicePageResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != 200 || page.Limit != 2 {
				t.Fatalf("cursor response: %d %s, error %v", rec.Code, rec.Body, err)
			}
			if strings.Contains(rec.Body.String(), `"total"`) || strings.Contains(rec.Body.String(), `"offset"`) {
				t.Fatalf("unexpected count or offset in cursor response: %s", rec.Body)
			}
			if len(page.Items) != len(wantIDs) {
				t.Fatalf("got %d items, want %d", len(page.Items), len(wantIDs))
			}
			for index, id := range wantIDs {
				if want := fmt.Sprintf("00000000-0000-4000-8000-%012d", id); page.Items[index].ID != want {
					t.Fatalf("item %d: got %s, want %s", index, page.Items[index].ID, want)
				}
			}
			return page
		}

		first := readCursorPage(acmeAvailable+"start", 1, 21)
		for _, path := range []string{
			"/devices?cursor=" + first.NextCursor,
			"/devices?brand=Other&state=available&q=router&cursor=" + first.NextCursor,
			"/devices?brand=Acme&state=available&q=switch&cursor=" + first.NextCursor,
			"/devices?cursor=invalid",
			"/devices?cursor=",
			"/devices?cursor=start&cursor=start",
			"/devices?cursor=start&offset=0",
		} {
			if rec := request(handler, "GET", path, "", ""); rec.Code != 400 {
				t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
			}
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO devices (id, name, brand_id, state, created_at)
			SELECT '00000000-0000-4000-8000-000000000025', 'Newer', id, 'available', '2026-01-03'
			FROM brands WHERE name = 'Acme'`); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `
			UPDATE devices SET deleted_at = now() WHERE id = '00000000-0000-4000-8000-000000000021'`); err != nil {
			t.Fatal(err)
		}
		cursor := first.NextCursor
		for high := 20; high > 2; high -= 2 {
			if cursor == "" {
				t.Fatalf("cursor missing before device %d", high)
			}
			page := readCursorPage(acmeAvailable+cursor+"&brand=Acme", high, high-1)
			cursor = page.NextCursor
		}
		if cursor == "" {
			t.Fatal("cursor missing before last device")
		}
		if page := readCursorPage(acmeAvailable+cursor, 2); page.NextCursor != "" {
			t.Fatalf("last page returned a cursor: %s", page.NextCursor)
		}
		if page := readCursorPage("/devices?limit=2&brand=Absent&cursor=start"); page.NextCursor != "" {
			t.Fatalf("empty page returned a cursor: %s", page.NextCursor)
		}
	})

}

func TestDeviceMutationRequestTimeout(t *testing.T) {
	// A nil repository ensures an expired request returns before database access.
	handler := New(device.NewService(nil, nil), nil, nil, slog.Default()).Handler()
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	req := httptest.NewRequest(http.MethodPatch, "/devices/"+uuid.NewString(), strings.NewReader(`{"state":"in-use"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req.WithContext(ctx))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"code":"request_timeout"`) {
		t.Fatalf("timeout response: %d %s", rec.Code, rec.Body)
	}
}
