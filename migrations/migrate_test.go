package migrations_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"devices-api/internal/testdb"
	"devices-api/migrations"
)

func TestConcurrentMigrationReapply(t *testing.T) {
	pool := testdb.Open(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			conn, err := pool.Acquire(ctx)
			if err != nil {
				results <- err
				return
			}
			defer conn.Release()
			results <- migrations.Apply(ctx, conn.Conn())
		}()
	}
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM devices_schema_versions").Scan(&count); err != nil || count != 1 {
		t.Fatalf("applied versions = %d, error = %v", count, err)
	}
}

func TestMigrationRejectsIncompatibleAppliedSchema(t *testing.T) {
	pool := testdb.Open(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "ALTER TABLE devices RENAME COLUMN brand_id TO brand"); err != nil {
		t.Fatal(err)
	}
	if err := migrations.Apply(ctx, conn.Conn()); !errors.Is(err, migrations.ErrSchemaMismatch) {
		t.Fatalf("migration returned %v, want %v", err, migrations.ErrSchemaMismatch)
	}
}
