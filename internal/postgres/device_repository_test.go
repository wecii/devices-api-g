package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"devices-api/internal/device"
	"devices-api/internal/postgres"
	"devices-api/internal/testdb"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestConcurrentMutations(t *testing.T) {
	pool := testdb.Open(t)
	repo := postgres.New(pool)
	first, second := device.NewService(repo, nil), device.NewService(repo, nil)
	name, brand, available, inUse := "Router", "Acme", device.Available, device.InUse

	for _, scenario := range []string{"state vs brand", "state vs delete", "name vs brand"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			d, err := first.Create(ctx, device.Changes{Name: &name, Brand: &brand, State: &available})
			if err != nil {
				t.Fatal(err)
			}
			newName, newBrand := "Switch", "Other"
			start := make(chan struct{})
			results := make(chan error, 2)
			go func() {
				<-start
				change := device.Changes{State: &inUse}
				if scenario == "name vs brand" {
					change = device.Changes{Name: &newName}
				}
				_, err := first.Update(ctx, d.ID, change)
				results <- err
			}()
			go func() {
				<-start
				if scenario == "state vs delete" {
					results <- second.Delete(ctx, d.ID)
					return
				}
				_, err := second.Update(ctx, d.ID, device.Changes{Brand: &newBrand})
				results <- err
			}()
			close(start)
			a, b := <-results, <-results
			got, err := first.Get(ctx, d.ID)
			switch scenario {
			case "state vs brand":
				if err != nil || got.State != inUse || got.CreatedAt != d.CreatedAt ||
					!validPair(a, b, device.ErrInUseUpdate, got.Brand == brand, got.Brand == newBrand) {
					t.Fatalf("invalid serial result: %v, %v, %+v, %v", a, b, got, err)
				}
			case "state vs delete":
				deleted := errors.Is(err, device.ErrNotFound) && oneSucceeded(a, b, device.ErrNotFound)
				retained := err == nil && got.State == inUse && oneSucceeded(a, b, device.ErrInUseDelete)
				if !deleted && !retained {
					t.Fatalf("invalid serial result: %v, %v, %+v, %v", a, b, got, err)
				}
				var storedState device.State
				var marked bool
				if err := pool.QueryRow(ctx, "SELECT state, deleted_at IS NOT NULL FROM devices WHERE id = $1", d.ID).
					Scan(&storedState, &marked); err != nil || marked != deleted ||
					(deleted && storedState != available) || (retained && storedState != inUse) {
					t.Fatalf("unexpected retained row: state %s, marked %t, error %v", storedState, marked, err)
				}
			case "name vs brand":
				if a != nil || b != nil || err != nil || got.Name != newName || got.Brand != newBrand {
					t.Fatalf("lost update: %v, %v, %+v, %v", a, b, got, err)
				}
			}
		})
	}
}

func validPair(a, b, conflict error, unchanged, changed bool) bool {
	return (a == nil && b == nil && changed) || (oneSucceeded(a, b, conflict) && unchanged)
}

func oneSucceeded(a, b, conflict error) bool {
	return (a == nil && errors.Is(b, conflict)) || (b == nil && errors.Is(a, conflict))
}

func TestUpdateReadsCommittedLockedRow(t *testing.T) {
	pool := testdb.Open(t)
	repo := postgres.New(pool)
	service := device.NewService(repo, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	name, brand, available := "Router", "Acme", device.Available
	d, err := service.Create(ctx, device.Changes{Name: &name, Brand: &brand, State: &available})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, "UPDATE devices SET state = 'in-use' WHERE id = $1", d.ID); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		other := "Other"
		_, err := service.Update(ctx, d.ID, device.Changes{Brand: &other})
		result <- err
	}()
	waitForDeviceLock(t, ctx, pool, tx, result)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, device.ErrInUseUpdate) {
		t.Fatalf("expected in-use conflict, got %v", err)
	}
}

func TestSoftDeleteWaitsForLockedRow(t *testing.T) {
	pool := testdb.Open(t)
	service := device.NewService(postgres.New(pool), nil)
	name, brand, available := "Router", "Acme", device.Available

	for _, tc := range []struct {
		name     string
		firstSQL string
		second   func(context.Context, string) error
		want     error
	}{
		{"state change before delete", "UPDATE devices SET state = 'in-use' WHERE id = $1", service.Delete, device.ErrInUseDelete},
		{"soft delete before delete", "UPDATE devices SET deleted_at = statement_timestamp() WHERE id = $1", service.Delete, device.ErrNotFound},
		{"soft delete before update", "UPDATE devices SET deleted_at = statement_timestamp() WHERE id = $1",
			func(ctx context.Context, id string) error {
				other := "Other"
				_, err := service.Update(ctx, id, device.Changes{Brand: &other})
				return err
			}, device.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			d, err := service.Create(ctx, device.Changes{Name: &name, Brand: &brand, State: &available})
			if err != nil {
				t.Fatal(err)
			}
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(context.Background())
			if _, err := tx.Exec(ctx, tc.firstSQL, d.ID); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() { result <- tc.second(ctx, d.ID) }()
			waitForDeviceLock(t, ctx, pool, tx, result)
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-result; !errors.Is(err, tc.want) {
				t.Fatalf("waiting mutation returned %v, want %v", err, tc.want)
			}
		})
	}
}

func waitForDeviceLock(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tx pgx.Tx, result <-chan error) {
	t.Helper()
	// Observe the actual row-lock wait before releasing the first transaction.
	for {
		var waiting bool
		err := pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)) AND query LIKE 'SELECT%FOR UPDATE')", tx.Conn().PgConn().PID()).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("mutation returned before lock release: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
}
