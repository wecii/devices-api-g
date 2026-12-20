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
	pool := testdb.Open(t)
	testdb.SeedBrands(t, pool, "Acme", "Other")
	repo := postgres.New(pool)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var switchPosition device.ListPosition
	for _, d := range []device.Device{
		{ID: "00000000-0000-0000-0000-000000000001", Name: "Router", Brand: "Acme", State: device.Available},
		{ID: "00000000-0000-0000-0000-000000000002", Name: "Switch", Brand: "Acme", State: device.InUse},
		{ID: "00000000-0000-0000-0000-000000000003", Name: "Bridge", Brand: "Other", State: device.Available},
		{ID: "00000000-0000-0000-0000-000000000004", Name: "Deleted", Brand: "Acme", State: device.Available},
	} {
		created, _, err := repo.Create(ctx, d)
		if err != nil {
			t.Fatal(err)
		}
		if d.Name == "Switch" {
			switchPosition = device.ListPosition{CreatedAt: created.CreatedAt, ID: created.ID}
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
		item    string
	}{
		{"combined filters", device.ListOptions{Brands: []string{"Acme"}, States: []device.State{device.Available}, Limit: 1}, "Router"},
		{"state filter", device.ListOptions{States: []device.State{device.InUse}, Limit: 1}, "Switch"},
		{"second page", device.ListOptions{Brands: []string{"Acme"}, Limit: 1, Before: &switchPosition}, "Router"},
		{"soft-deleted search match", device.ListOptions{Brands: []string{"Acme"}, Limit: 1, Search: "Deleted"}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			items, err := repo.List(ctx, test.options)
			if err != nil {
				t.Fatal(err)
			}
			if test.item == "" {
				if items == nil || len(items) != 0 {
					t.Fatalf("expected an empty page, got %+v", items)
				}
			} else if len(items) != 1 || items[0].Name != test.item {
				t.Fatalf("expected %q, got %+v", test.item, items)
			}
		})
	}

	// A negative limit is rejected by PostgreSQL.
	if _, err := repo.List(ctx, device.ListOptions{Limit: -1}); err == nil {
		t.Fatal("negative limit succeeded")
	}
}
