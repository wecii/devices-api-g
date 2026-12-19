package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"devices-api/internal/device"
	"devices-api/internal/postgres"
	"devices-api/internal/testdb"
)

func TestConcurrentCreatesShareBrand(t *testing.T) {
	pool := testdb.Open(t)
	repo := postgres.New(pool)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start, results := make(chan struct{}), make(chan error, 2)
	for _, id := range []string{"00000000-0000-0000-0000-000000000001", "00000000-0000-0000-0000-000000000002"} {
		go func() {
			<-start
			_, err := repo.Create(ctx, device.Device{ID: id, Name: "Router", Brand: "Acme", State: device.Available})
			results <- err
		}()
	}
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	var brands, devices int
	err := pool.QueryRow(ctx, "SELECT count(DISTINCT b.id), count(*) FROM devices d JOIN brands b ON b.id = d.brand_id WHERE b.name = 'Acme'").Scan(&brands, &devices)
	if err != nil || brands != 1 || devices != 2 {
		t.Fatalf("brands = %d, devices = %d, error = %v", brands, devices, err)
	}
}

func TestFailedDeviceWritesRollBackBrandChanges(t *testing.T) {
	pool := testdb.Open(t)
	repo := postgres.New(pool)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	d := device.Device{ID: "00000000-0000-0000-0000-000000000001", Name: "Router", Brand: "Acme", State: device.Available}
	if _, err := repo.Create(ctx, d); err != nil {
		t.Fatal(err)
	}
	d.Brand = "Other"
	if _, err := repo.Create(ctx, d); err == nil {
		t.Fatal("duplicate device ID succeeded")
	}
	d.ID = "00000000-0000-0000-0000-000000000002"
	d.Brand = ""
	if _, err := repo.Create(ctx, d); err == nil {
		t.Fatal("empty brand succeeded")
	}
	const originalID = "00000000-0000-0000-0000-000000000001"
	if _, err := repo.Update(ctx, originalID, func(current device.Device) (device.Device, error) {
		current.Brand = ""
		return current, nil
	}); err == nil {
		t.Fatal("update to empty brand succeeded")
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM brands").Scan(&count); err != nil || count != 1 {
		t.Fatalf("brands = %d, error = %v", count, err)
	}
	got, err := repo.Get(ctx, originalID)
	if err != nil || got.Brand != "Acme" {
		t.Fatalf("device = %+v, error = %v", got, err)
	}
}

func TestBrandRepository(t *testing.T) {
	repo := postgres.New(testdb.Open(t))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	first, err := repo.CreateBrand(ctx, "Zeta")
	if err != nil {
		t.Fatal(err)
	}
	second, err := repo.CreateBrand(ctx, "Alpha")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateBrand(ctx, second.Name); !errors.Is(err, device.ErrBrandExists) {
		t.Fatalf("duplicate create: %v", err)
	}
	brands, err := repo.ListBrands(ctx)
	if err != nil || len(brands) != 2 || brands[0] != second || brands[1] != first {
		t.Fatalf("brands = %+v, error = %v", brands, err)
	}
	updated, err := repo.UpdateBrand(ctx, first.ID, "Beta")
	if err != nil || updated.ID != first.ID || updated.Name != "Beta" {
		t.Fatalf("updated brand = %+v, error = %v", updated, err)
	}
	got, err := repo.GetBrand(ctx, first.ID)
	if err != nil || got != updated {
		t.Fatalf("brand = %+v, error = %v", got, err)
	}

	d := device.Device{ID: "00000000-0000-0000-0000-000000000001", Name: "Router", Brand: updated.Name, State: device.Available}
	if _, err := repo.Create(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteBrand(ctx, first.ID); !errors.Is(err, device.ErrBrandReferenced) {
		t.Fatalf("delete referenced brand: %v", err)
	}
	if err := repo.DeleteBrand(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteBrand(ctx, second.ID); !errors.Is(err, device.ErrBrandNotFound) {
		t.Fatalf("delete missing brand: %v", err)
	}
	if _, err := repo.GetBrand(ctx, second.ID); !errors.Is(err, device.ErrBrandNotFound) {
		t.Fatalf("get missing brand: %v", err)
	}
}

func TestBrandRenameChecksStateAfterLockWait(t *testing.T) {
	pool := testdb.Open(t)
	repo := postgres.New(pool)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	brand, err := repo.CreateBrand(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	d, err := repo.Create(ctx, device.Device{
		ID: "00000000-0000-0000-0000-000000000001", Name: "Router",
		Brand: brand.Name, State: device.Available,
	})
	if err != nil {
		t.Fatal(err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rollbackTestTransaction(t, tx)
	if _, err := tx.Exec(ctx, "SELECT id FROM brands WHERE id = $1 FOR KEY SHARE", brand.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "UPDATE devices SET state = 'in-use' WHERE id = $1", d.ID); err != nil {
		t.Fatal(err)
	}

	result := make(chan error, 1)
	go func() {
		_, err := repo.UpdateBrand(ctx, brand.ID, "Renamed")
		result <- err
	}()
	waitForRowLock(ctx, t, pool, tx, result)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, device.ErrBrandInUse) {
		t.Fatalf("rename returned %v, want %v", err, device.ErrBrandInUse)
	}
}
