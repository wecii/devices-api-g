package httpapi

import (
	"bufio"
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

func TestSSECommittedChanges(t *testing.T) {
	pool := testdb.Open(t)
	testdb.SeedBrands(t, pool, "Acme", "Other", "Updated")
	repo := postgres.New(pool)
	hub := event.NewHub(2, 32)
	api := New(device.NewService(repo, hub.Publish), hub, nil, slog.Default())
	server := httptest.NewServer(api.Handler())
	defer server.Close()
	defer hub.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first := subscribeToDeviceEvents(t, ctx, server)
	second := subscribeToDeviceEvents(t, ctx, server)
	handler := api.Handler()
	if rec := request(handler, "GET", "/devices/events", "", ""); rec.Code != 503 {
		t.Fatalf("subscription limit returned %d", rec.Code)
	}
	if rec := request(handler, "POST", "/devices/events", "{}", "application/json"); rec.Code != 405 || rec.Header().Get("Allow") != "GET" {
		t.Fatalf("SSE wrong method response: %d %v", rec.Code, rec.Header())
	}
	call := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := request(handler, method, path, body, "application/json")
		if rec.Code != want {
			t.Fatalf("%s %s: %d %s, want %d", method, path, rec.Code, rec.Body, want)
		}
		return rec
	}
	path := call("POST", "/devices", `{"name":"Router","brand":"Acme","state":"available"}`, 201).Header().Get("Location")
	id := strings.TrimPrefix(path, "/devices/")
	call("PATCH", path, `{"brand":"Other"}`, 200)
	call("PATCH", path, `{"brand":"Other","state":"available"}`, 200)

	// A deferred constraint fails during COMMIT after UPDATE RETURNING succeeded.
	_, err := pool.Exec(ctx, `
		CREATE FUNCTION reject_inactive() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.state = 'inactive' THEN RAISE EXCEPTION 'test commit failure'; END IF;
			RETURN NEW;
		END; $$;
		CREATE CONSTRAINT TRIGGER reject_inactive AFTER UPDATE ON devices
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_inactive();
	`)
	if err != nil {
		t.Fatal(err)
	}
	call("PATCH", path, `{"state":"inactive"}`, 500)
	stored, err := repo.Get(ctx, id)
	if err != nil || stored.State != device.Available {
		t.Fatalf("rollback left %+v, %v", stored, err)
	}

	call("PATCH", path, `{"state":"in-use","brand":"Updated"}`, 200)
	for _, reader := range []*bufio.Reader{first, second} {
		if change := readDeviceEvent(t, reader); change != (stateChangeResponse{id, device.Available, device.InUse}) {
			t.Fatalf("unexpected event: %+v", change)
		}
	}
	stored, err = repo.Get(ctx, id)
	if err != nil || stored.State != device.InUse {
		t.Fatalf("event did not reflect committed state: %+v, %v", stored, err)
	}
	call("PATCH", path, `{"state":"available","brand":"Denied"}`, 409)
	call("DELETE", path, "", 409)
	call("PATCH", path, `{"state":"available"}`, 200)
	for _, reader := range []*bufio.Reader{first, second} {
		if change := readDeviceEvent(t, reader); change != (stateChangeResponse{id, device.InUse, device.Available}) {
			t.Fatalf("unexpected event: %+v", change)
		}
	}
	call("DELETE", path, "", 204)
	hub.Close()
	for _, reader := range []*bufio.Reader{first, second} {
		if line, err := reader.ReadString('\n'); line != "" || !errors.Is(err, io.EOF) {
			t.Fatalf("expected stream shutdown, got %q, %v", line, err)
		}
	}
}

func subscribeToDeviceEvents(t *testing.T, ctx context.Context, server *httptest.Server) *bufio.Reader {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/devices/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := resp.Body.Close(); err != nil {
			t.Errorf("close SSE response: %v", err)
		}
	})
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("invalid SSE response: %+v", resp)
	}
	reader := bufio.NewReader(resp.Body)
	if line, err := reader.ReadString('\n'); err != nil || line != ": connected\n" {
		t.Fatalf("SSE handshake: %q, %v", line, err)
	}
	if line, err := reader.ReadString('\n'); err != nil || line != "\n" {
		t.Fatalf("SSE handshake delimiter: %q, %v", line, err)
	}
	return reader
}

func readDeviceEvent(t *testing.T, reader *bufio.Reader) stateChangeResponse {
	t.Helper()
	if line, err := reader.ReadString('\n'); err != nil || line != "event: device.state.changed\n" {
		t.Fatalf("event header: %q, %v", line, err)
	}
	line, err := reader.ReadString('\n')
	var change stateChangeResponse
	if err != nil || !strings.HasPrefix(line, "data: ") || json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &change) != nil {
		t.Fatalf("event data: %q, %v", line, err)
	}
	if line, err := reader.ReadString('\n'); err != nil || line != "\n" {
		t.Fatalf("event delimiter: %q, %v", line, err)
	}
	return change
}

func TestSSEDisconnectReleasesSubscription(t *testing.T) {
	hub := event.NewHub(1, 1)
	defer hub.Close()
	handler := New(nil, hub, nil, slog.Default()).Handler()
	finished := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(finished)
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/devices/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatalf("close SSE response: %v", err)
	}
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("stream did not terminate after disconnect")
	}
	handle, err := hub.Subscribe()
	if err != nil {
		t.Fatal("disconnected subscriber still occupies capacity")
	}
	handle.Cancel()
}

func TestConcurrentCommittedEventChain(t *testing.T) {
	pool := testdb.Open(t)
	testdb.SeedBrands(t, pool, "Acme")
	repo := postgres.New(pool)
	hub := event.NewHub(1, 8)
	defer hub.Close()
	sub, err := hub.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()
	service := device.NewService(repo, hub.Publish)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	name, brand, initial := "Router", "Acme", device.Available
	d, _, err := service.Create(ctx, device.Changes{Name: &name, Brand: &brand, State: &initial})
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, state := range []device.State{device.InUse, device.Inactive} {
		go func() {
			<-start
			_, _, err := service.Update(ctx, d.ID, device.Changes{State: &state})
			results <- err
		}()
	}
	close(start)
	for range 2 {
		select {
		case err := <-results:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}

	previous := initial
	for range 2 {
		select {
		case change := <-sub.Events:
			if change.DeviceID != d.ID || change.PreviousState != previous || change.NewState == previous {
				t.Fatalf("event breaks state chain after %s: %+v", previous, change)
			}
			previous = change.NewState
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	stored, err := repo.Get(ctx, d.ID)
	if err != nil || stored.State != previous {
		t.Fatalf("stored state %q differs from last event %q: %v", stored.State, previous, err)
	}
	if _, _, err := service.Update(ctx, d.ID, device.Changes{State: &initial}); err != nil {
		t.Fatal(err)
	}
	select {
	case change := <-sub.Events:
		if change.PreviousState != previous || change.NewState != initial {
			t.Fatalf("unexpected final event: %+v", change)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := service.Delete(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	// Publish enqueues synchronously, so an empty buffer proves DELETE did not publish.
	select {
	case change := <-sub.Events:
		t.Fatalf("unexpected event after delete: %+v", change)
	default:
	}
}
