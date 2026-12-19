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
	newName, newBrand := "Switch", "Other"

	update := func(service *device.Service, changes device.Changes) func(context.Context, string) error {
		return func(ctx context.Context, id string) error {
			_, err := service.Update(ctx, id, changes)
			return err
		}
	}
	markInUse := update(first, device.Changes{State: &inUse})
	changeBrand := update(second, device.Changes{Brand: &newBrand})

	for _, scenario := range []struct {
		name          string
		first, second func(context.Context, string) error
		check         func(*testing.T, context.Context, device.Device, device.Device, error, error, error)
	}{
		{
			name: "state vs brand", first: markInUse, second: changeBrand,
			check: func(t *testing.T, _ context.Context, original, got device.Device, stateErr, brandErr, readErr error) {
				renamedFirst := brandErr == nil && got.Brand == newBrand
				markedFirst := errors.Is(brandErr, device.ErrInUseUpdate) && got.Brand == brand
				if stateErr != nil || readErr != nil || got.State != inUse || got.CreatedAt != original.CreatedAt || (!renamedFirst && !markedFirst) {
					t.Fatalf("invalid serial result: state %v, brand %v, device %+v, read %v", stateErr, brandErr, got, readErr)
				}
			},
		},
		{
			name: "state vs delete", first: markInUse, second: second.Delete,
			check: func(t *testing.T, ctx context.Context, original, got device.Device, stateErr, deleteErr, readErr error) {
				deleted := deleteErr == nil && errors.Is(stateErr, device.ErrNotFound) && errors.Is(readErr, device.ErrNotFound)
				retained := stateErr == nil && errors.Is(deleteErr, device.ErrInUseDelete) && readErr == nil && got.State == inUse
				if !deleted && !retained {
					t.Fatalf("invalid serial result: state %v, delete %v, device %+v, read %v", stateErr, deleteErr, got, readErr)
				}
				wantState := inUse
				if deleted {
					wantState = available
				}
				var storedState device.State
				var marked bool
				err := pool.QueryRow(ctx, "SELECT state, deleted_at IS NOT NULL FROM devices WHERE id = $1", original.ID).Scan(&storedState, &marked)
				if err != nil || marked != deleted || storedState != wantState {
					t.Fatalf("unexpected retained row: state %s, marked %t, error %v", storedState, marked, err)
				}
			},
		},
		{
			name: "name vs brand", first: update(first, device.Changes{Name: &newName}), second: changeBrand,
			check: func(t *testing.T, _ context.Context, _, got device.Device, nameErr, brandErr, readErr error) {
				if nameErr != nil || brandErr != nil || readErr != nil || got.Name != newName || got.Brand != newBrand {
					t.Fatalf("lost update: name %v, brand %v, device %+v, read %v", nameErr, brandErr, got, readErr)
				}
			},
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			original, err := first.Create(ctx, device.Changes{Name: &name, Brand: &brand, State: &available})
			if err != nil {
				t.Fatal(err)
			}

			start := make(chan struct{})
			firstResult, secondResult := make(chan error, 1), make(chan error, 1)
			go func() {
				<-start
				firstResult <- scenario.first(ctx, original.ID)
			}()
			go func() {
				<-start
				secondResult <- scenario.second(ctx, original.ID)
			}()
			close(start)
			firstErr, secondErr := <-firstResult, <-secondResult

			got, readErr := first.Get(ctx, original.ID)
			scenario.check(t, ctx, original, got, firstErr, secondErr, readErr)
		})
	}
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
	defer rollbackTestTransaction(t, tx)
	if _, err := tx.Exec(ctx, "UPDATE devices SET state = 'in-use' WHERE id = $1", d.ID); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		other := "Other"
		_, err := service.Update(ctx, d.ID, device.Changes{Brand: &other})
		result <- err
	}()
	waitForRowLock(ctx, t, pool, tx, result)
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
			defer rollbackTestTransaction(t, tx)
			if _, err := tx.Exec(ctx, tc.firstSQL, d.ID); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() { result <- tc.second(ctx, d.ID) }()
			waitForRowLock(ctx, t, pool, tx, result)
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-result; !errors.Is(err, tc.want) {
				t.Fatalf("waiting mutation returned %v, want %v", err, tc.want)
			}
		})
	}
}

func waitForRowLock(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tx pgx.Tx, result <-chan error) {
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

func rollbackTestTransaction(t *testing.T, tx pgx.Tx) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		t.Errorf("roll back test transaction: %v", err)
	}
}
