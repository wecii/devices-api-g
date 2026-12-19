package postgres_test

import (
	"context"
	"testing"
	"time"

	"devices-api/internal/device"
	"devices-api/internal/postgres"
	"devices-api/internal/testdb"
)

func TestListFiltersAndPagination(t *testing.T) {
	repo := postgres.New(testdb.Open(t))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	for _, d := range []device.Device{
		{ID: "00000000-0000-0000-0000-000000000001", Name: "Router", Brand: "Acme", State: device.Available},
		{ID: "00000000-0000-0000-0000-000000000002", Name: "Switch", Brand: "Acme", State: device.InUse},
		{ID: "00000000-0000-0000-0000-000000000003", Name: "Bridge", Brand: "Other", State: device.Available},
		{ID: "00000000-0000-0000-0000-000000000004", Name: "Deleted", Brand: "Acme", State: device.Available},
	} {
		if _, err := repo.Create(ctx, d); err != nil {
			t.Fatal(err)
		}
		if d.Name == "Deleted" {
			if err := repo.Delete(ctx, d.ID, func(device.Device) error { return nil }); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, test := range []struct {
		name    string
		options device.ListOptions
		total   int64
		item    string
	}{
		{"combined filters", device.ListOptions{Brand: "Acme", State: device.Available, Limit: 1}, 1, "Router"},
		{"state filter", device.ListOptions{State: device.InUse, Limit: 1}, 1, "Switch"},
		{"second page", device.ListOptions{Brand: "Acme", Limit: 1, Offset: 1}, 2, "Router"},
		{"past end", device.ListOptions{Brand: "Acme", Limit: 1, Offset: 2}, 2, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			page, err := repo.List(ctx, test.options)
			if err != nil || page.Total != test.total {
				t.Fatalf("page = %+v, error = %v", page, err)
			}
			if test.item == "" {
				if page.Items == nil || len(page.Items) != 0 {
					t.Fatalf("expected an empty page, got %+v", page.Items)
				}
			} else if len(page.Items) != 1 || page.Items[0].Name != test.item {
				t.Fatalf("expected %q, got %+v", test.item, page.Items)
			}
		})
	}

	// A negative limit is rejected by PostgreSQL after the count succeeds.
	if _, err := repo.List(ctx, device.ListOptions{Limit: -1}); err == nil {
		t.Fatal("negative limit succeeded")
	}
}
