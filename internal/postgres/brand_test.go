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
	testdb.SeedBrands(t, pool, "Acme")
	repo := postgres.New(pool)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start, results := make(chan struct{}), make(chan error, 2)
	for _, id := range []string{"00000000-0000-0000-0000-000000000001", "00000000-0000-0000-0000-000000000002"} {
		go func() {
			<-start
			_, _, err := repo.Create(ctx, device.Device{ID: id, Name: "Router", Brand: "Acme", State: device.Available})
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

func TestDeviceUpdateRejectsUnknownBrand(t *testing.T) {
	pool := testdb.Open(t)
	testdb.SeedBrands(t, pool, "Acme")
	repo := postgres.New(pool)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	d := device.Device{ID: "00000000-0000-0000-0000-000000000001", Name: "Router", Brand: "Acme", State: device.Available}
	if _, _, err := repo.Create(ctx, d); err != nil {
		t.Fatal(err)
	}
	const originalID = "00000000-0000-0000-0000-000000000001"
	if _, err := repo.Update(ctx, originalID, func(current device.Device) (device.Device, error) {
		current.Brand = "Other"
		return current, nil
	}); !errors.Is(err, device.ErrUnknownDeviceBrand) {
		t.Fatalf("update with unknown brand: %v", err)
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM brands").Scan(&count); err != nil || count != 1 {
		t.Fatalf("update must not create brands: count = %d, error = %v", count, err)
	}
	got, err := repo.Get(ctx, originalID)
	if err != nil || got.Brand != "Acme" {
		t.Fatalf("device = %+v, error = %v", got, err)
	}
}

func TestBrandRepository(t *testing.T) {
	pool := testdb.Open(t)
	repo := postgres.New(pool)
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
	updated, changed, err := repo.UpdateBrand(ctx, first.ID, "Beta")
	if err != nil || !changed || updated.ID != first.ID || updated.Name != "Beta" {
		t.Fatalf("updated brand = %+v, error = %v", updated, err)
	}
	got, err := repo.GetBrand(ctx, first.ID)
	if err != nil || got != updated {
		t.Fatalf("brand = %+v, error = %v", got, err)
	}

	d := device.Device{ID: "00000000-0000-0000-0000-000000000001", Name: "Router", Brand: updated.Name, State: device.Available}
	if _, _, err := repo.Create(ctx, d); err != nil {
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
	var retained bool
	err = pool.QueryRow(ctx, "SELECT deleted_at IS NOT NULL FROM brands WHERE id = $1", second.ID).Scan(&retained)
	if err != nil || !retained {
		t.Fatalf("retained deleted brand = %v, error = %v", retained, err)
	}
	brands, err = repo.ListBrands(ctx)
	if err != nil || len(brands) != 1 || brands[0] != updated {
		t.Fatalf("active brands after deletion = %+v, error = %v", brands, err)
	}
	replacement, err := repo.CreateBrand(ctx, second.Name)
	if err != nil || replacement.ID == second.ID {
		t.Fatalf("reused name: brand = %+v, error = %v", replacement, err)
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
	d, _, err := repo.Create(ctx, device.Device{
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
		_, _, err := repo.UpdateBrand(ctx, brand.ID, "Renamed")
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

func TestDeviceUpdateRejectsOldBrandNameAfterRename(t *testing.T) {
	pool := testdb.Open(t)
	testdb.SeedBrands(t, pool, "Acme")
	repo := postgres.New(pool)
	service := device.NewService(repo, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	name, brand, available := "Router", "Acme", device.Available
	d, _, err := service.Create(ctx, device.Changes{Name: &name, Brand: &brand, State: &available})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rollbackTestTransaction(t, tx)
	if _, err := tx.Exec(ctx, "UPDATE brands SET name = 'Beta' WHERE name = $1", brand); err != nil {
		t.Fatal(err)
	}

	result := make(chan error, 1)
	inUse := device.InUse
	go func() {
		_, err := service.Update(ctx, d.ID, device.Changes{Brand: &brand, State: &inUse})
		result <- err
	}()
	waitForRowLock(ctx, t, pool, tx, result)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, device.ErrUnknownDeviceBrand) {
		t.Fatalf("update with old brand name: %v", err)
	}
	persisted, err := repo.Get(ctx, d.ID)
	if err != nil || persisted.Brand != "Beta" || persisted.State != available {
		t.Fatalf("persisted device = %+v, error = %v", persisted, err)
	}
}

func TestBrandDeleteChecksCommittedActiveReferences(t *testing.T) {
	for _, active := range []bool{true, false} {
		name := "committed active device blocks deletion"
		if !active {
			name = "committed soft delete permits brand deletion"
		}
		t.Run(name, func(t *testing.T) {
			pool := testdb.Open(t)
			repo := postgres.New(pool)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			brand, err := repo.CreateBrand(ctx, "Acme")
			if err != nil {
				t.Fatal(err)
			}
			const id = "00000000-0000-4000-8000-000000000001"
			if !active {
				if _, _, err := repo.Create(ctx, device.Device{
					ID: id, Name: "Router", Brand: brand.Name, State: device.Available,
				}); err != nil {
					t.Fatal(err)
				}
			}
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer rollbackTestTransaction(t, tx)

			if _, err := tx.Exec(ctx, "SELECT id FROM brands WHERE id = $1 FOR SHARE", brand.ID); err != nil {
				t.Fatal(err)
			}
			if active {
				const insert = `INSERT INTO devices (id, name, brand_id, state)
					VALUES ($1, 'Router', $2, 'available')`
				if _, err := tx.Exec(ctx, insert, id, brand.ID); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := tx.Exec(ctx, "UPDATE devices SET deleted_at = now() WHERE id = $1", id); err != nil {
					t.Fatal(err)
				}
			}

			result := make(chan error, 1)
			go func() { result <- repo.DeleteBrand(ctx, brand.ID) }()
			waitForRowLock(ctx, t, pool, tx, result)
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}

			var want error
			if active {
				want = device.ErrBrandReferenced
			}
			if err := <-result; !errors.Is(err, want) {
				t.Fatalf("delete brand returned %v, want %v", err, want)
			}
			var retainedID int64
			if err := pool.QueryRow(ctx, "SELECT brand_id FROM devices WHERE id = $1", id).Scan(&retainedID); err != nil || retainedID != brand.ID {
				t.Fatalf("historical reference = %d, error = %v", retainedID, err)
			}
		})
	}
}

func TestDeviceCreateAfterBrandDeletedWhileWaitingUsesNewBrand(t *testing.T) {
	pool := testdb.Open(t)
	repo := postgres.New(pool)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	brand, err := repo.CreateBrand(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rollbackTestTransaction(t, tx)

	if _, err := tx.Exec(ctx, "SELECT id FROM brands WHERE id = $1 FOR UPDATE", brand.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "UPDATE brands SET deleted_at = now() WHERE id = $1", brand.ID); err != nil {
		t.Fatal(err)
	}

	type outcome struct {
		created bool
		err     error
	}
	result := make(chan outcome, 1)
	go func() {
		_, created, err := repo.Create(ctx, device.Device{
			ID: "00000000-0000-4000-8000-000000000001", Name: "Router",
			Brand: brand.Name, State: device.Available,
		})
		result <- outcome{created, err}
	}()
	waitForRowLock(ctx, t, pool, tx, nil)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if got := <-result; got.err != nil || !got.created {
		t.Fatalf("create device = created %v, error %v; want a new brand", got.created, got.err)
	}
	var oldActive, newActive int
	err = pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE id = $1 AND deleted_at IS NULL),
		count(*) FILTER (WHERE id <> $1 AND deleted_at IS NULL AND name = 'Acme') FROM brands`, brand.ID).Scan(&oldActive, &newActive)
	if err != nil || oldActive != 0 || newActive != 1 {
		t.Fatalf("resurrected = %d, new active = %d, error = %v", oldActive, newActive, err)
	}
}
