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

func TestUpdateAfterBlockingTransactionRollsBack(t *testing.T) {
	pool := testdb.Open(t)
	testdb.SeedBrands(t, pool, "Acme", "Other")
	service := device.NewService(postgres.New(pool), nil)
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
	if _, err := tx.Exec(ctx, "UPDATE devices SET state = 'in-use' WHERE id = $1", d.ID); err != nil {
		t.Fatal(err)
	}

	result := make(chan error, 1)
	newBrand := "Other"
	go func() {
		_, _, err := service.Update(ctx, d.ID, device.Changes{Brand: &newBrand})
		result <- err
	}()
	waitForRowLock(ctx, t, pool, tx, result)
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	got, err := service.Get(ctx, d.ID)
	if err != nil || got.Brand != newBrand || got.State != available {
		t.Fatalf("device = %+v, error = %v", got, err)
	}
}

func TestCanceledUpdateWaitingForRowLock(t *testing.T) {
	pool := testdb.Open(t)
	testdb.SeedBrands(t, pool, "Acme", "Other")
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
	if _, err := tx.Exec(ctx, "UPDATE devices SET name = 'Switch' WHERE id = $1", d.ID); err != nil {
		t.Fatal(err)
	}

	waiting, stop := context.WithCancel(ctx)
	defer stop()
	newBrand := "Other"
	result := make(chan error, 1)
	go func() {
		_, _, err := service.Update(waiting, d.ID, device.Changes{Brand: &newBrand})
		result <- err
	}()
	waitForRowLock(ctx, t, pool, tx, result)
	stop()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("waiting update returned %v, want context.Canceled", err)
		}
	case <-ctx.Done():
		t.Fatal("update did not return while the row was still locked")
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	got, err := repo.Get(ctx, d.ID)
	if err != nil || got.Name != "Switch" || got.Brand != brand {
		t.Fatalf("after cancellation: device = %+v, error = %v", got, err)
	}
	got, _, err = service.Update(ctx, d.ID, device.Changes{Brand: &newBrand})
	if err != nil || got.Brand != newBrand || got.Name != "Switch" {
		t.Fatalf("after next update: device = %+v, error = %v", got, err)
	}
}
