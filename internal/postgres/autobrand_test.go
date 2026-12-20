package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"devices-api/internal/device"
	"devices-api/internal/postgres"
	"devices-api/internal/testdb"
)

func deviceID(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

func TestCreateMakesBrandOnlyWhenMissing(t *testing.T) {
	pool := testdb.Open(t)
	testdb.SeedBrands(t, pool, "Acme")
	repo := postgres.New(pool)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	for i, tc := range []struct {
		brand   string
		created bool
	}{{"Acme", false}, {"Fresh", true}, {"Fresh", false}} {
		d, created, err := repo.Create(ctx, device.Device{ID: deviceID(i + 1), Name: "Router", Brand: tc.brand, State: device.Available})
		if err != nil || created != tc.created || d.Brand != tc.brand {
			t.Fatalf("create %d (%s): device %+v, brand created %v, error %v", i, tc.brand, d, created, err)
		}
	}
	var brands int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM brands WHERE deleted_at IS NULL").Scan(&brands); err != nil || brands != 2 {
		t.Fatalf("active brands = %d, error = %v", brands, err)
	}
}

func TestCreateFailureRollsBackNewBrand(t *testing.T) {
	pool := testdb.Open(t)
	testdb.SeedBrands(t, pool, "Acme")
	repo := postgres.New(pool)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, _, err := repo.Create(ctx, device.Device{ID: deviceID(1), Name: "Router", Brand: "Acme", State: device.Available}); err != nil {
		t.Fatal(err)
	}
	// A duplicate primary key fails the device insert after the brand insert succeeded.
	_, created, err := repo.Create(ctx, device.Device{ID: deviceID(1), Name: "Router", Brand: "Fresh", State: device.Available})
	if err == nil || created {
		t.Fatalf("duplicate device ID: created = %v, error = %v", created, err)
	}
	var fresh int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM brands WHERE name = 'Fresh'").Scan(&fresh); err != nil || fresh != 0 {
		t.Fatalf("rolled-back brand rows = %d, error = %v", fresh, err)
	}
}

func TestConcurrentCreatesOfUnknownBrandCreateOneBrand(t *testing.T) {
	pool := testdb.Open(t)
	repo := postgres.New(pool)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const workers = 16
	var wg sync.WaitGroup
	start := make(chan struct{})
	type outcome struct {
		created bool
		err     error
	}
	results := make(chan outcome, workers)
	for i := range workers {
		wg.Go(func() {
			<-start
			_, created, err := repo.Create(ctx, device.Device{ID: deviceID(i + 1), Name: "Router", Brand: "Fresh", State: device.Available})
			results <- outcome{created, err}
		})
	}
	close(start)
	wg.Wait()
	close(results)
	createdCount := 0
	for r := range results {
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.created {
			createdCount++
		}
	}
	var active, devices int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM brands WHERE name = 'Fresh' AND deleted_at IS NULL").Scan(&active); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM devices").Scan(&devices); err != nil {
		t.Fatal(err)
	}
	if createdCount != 1 || active != 1 || devices != workers {
		t.Fatalf("brand creators = %d, active brands = %d, devices = %d", createdCount, active, devices)
	}
}

// TestDeviceCreateRacesBrandRenameAndDelete runs device creation against a rename and a
// delete of the same brand and checks the invariants that must hold for every interleaving.
func TestDeviceCreateRacesBrandRenameAndDelete(t *testing.T) {
	pool := testdb.Open(t)
	repo := postgres.New(pool)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	allowed := func(err error) bool {
		return err == nil || errors.Is(err, device.ErrBrandNotFound) || errors.Is(err, device.ErrBrandReferenced) || errors.Is(err, device.ErrBrandExists)
	}
	for round := range 25 {
		name := fmt.Sprintf("Racy %d", round)
		brand, err := repo.CreateBrand(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		errs := make(chan error, 8)
		for i := range 4 {
			wg.Go(func() {
				<-start
				_, _, err := repo.Create(ctx, device.Device{ID: deviceID(round*10 + i + 1), Name: "Router", Brand: name, State: device.Available})
				if err != nil {
					errs <- fmt.Errorf("create: %w", err)
				}
			})
		}
		wg.Go(func() {
			<-start
			if _, _, err := repo.UpdateBrand(ctx, brand.ID, name+" renamed"); !allowed(err) {
				errs <- fmt.Errorf("rename: %w", err)
			}
		})
		wg.Go(func() {
			<-start
			if err := repo.DeleteBrand(ctx, brand.ID); !allowed(err) {
				errs <- fmt.Errorf("delete: %w", err)
			}
		})
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("round %d: %v", round, err)
		}
	}
	var orphans, duplicates int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM devices d JOIN brands b ON b.id = d.brand_id
		WHERE d.deleted_at IS NULL AND b.deleted_at IS NOT NULL`).Scan(&orphans); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM (SELECT name FROM brands WHERE deleted_at IS NULL
		GROUP BY name HAVING count(*) > 1) d`).Scan(&duplicates); err != nil {
		t.Fatal(err)
	}
	if orphans != 0 || duplicates != 0 {
		t.Fatalf("active devices on deleted brands = %d, duplicate active brand names = %d", orphans, duplicates)
	}
}
