package postgres

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"devices-api/internal/device"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const columns = "d.id::text, d.name, b.name, d.state, d.created_at"
const devicesWithBrand = " FROM devices d JOIN brands b ON b.id = d.brand_id"
const activeDeviceByID = "SELECT " + columns + devicesWithBrand + " WHERE d.id = $1 AND d.deleted_at IS NULL"
const mutationColumns = "id::text, name, (SELECT name FROM brands WHERE id = devices.brand_id), state, created_at"

type Repository struct {
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

func (r *Repository) Create(ctx context.Context, d device.Device) (device.Device, bool, error) {
	var created device.Device
	var brandCreated bool
	err := pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		brandID, madeBrand, err := ensureActiveBrand(ctx, tx, d.Brand)
		if err != nil {
			return err
		}
		created, err = scan(tx.QueryRow(ctx, "INSERT INTO devices (id, name, brand_id, state) VALUES ($1, $2, $3, $4) RETURNING "+mutationColumns,
			d.ID, d.Name, brandID, d.State))
		brandCreated = madeBrand
		return err
	})
	if err != nil {
		return device.Device{}, false, dbError(err)
	}
	return created, brandCreated, nil
}

// ensureActiveBrand returns the ID of the active brand with the given name, creating it
// when absent. The partial unique index serializes concurrent creators: the loser of an
// insert race waits for the winner's transaction, then locks the committed row. A brand
// that was renamed or deleted between the insert and the lookup triggers another round.
func ensureActiveBrand(ctx context.Context, tx pgx.Tx, name string) (id int64, created bool, err error) {
	const insert = "INSERT INTO brands (name) VALUES ($1) ON CONFLICT (name) WHERE deleted_at IS NULL DO NOTHING RETURNING id"
	for range 5 {
		err = tx.QueryRow(ctx, insert, name).Scan(&id)
		if err == nil {
			// The uncommitted row is invisible to other transactions until commit.
			return id, true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return 0, false, dbError(err)
		}
		id, err = lockActiveBrandID(ctx, tx, name)
		if !errors.Is(err, pgx.ErrNoRows) {
			return id, false, err
		}
	}
	return 0, false, fmt.Errorf("%w: brand %q changed concurrently", device.ErrUnavailable, name)
}

func lockActiveBrandID(ctx context.Context, tx pgx.Tx, name string) (int64, error) {
	var id int64
	// Keep the active brand and its name stable through the device write.
	const query = "SELECT id FROM brands WHERE name = $1 AND deleted_at IS NULL FOR SHARE"
	err := tx.QueryRow(ctx, query, name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	return id, dbError(err)
}

func (r *Repository) Get(ctx context.Context, id string) (device.Device, error) {
	return scan(r.pool.QueryRow(ctx, activeDeviceByID, id))
}

func (r *Repository) List(ctx context.Context, options device.ListOptions) ([]device.Device, error) {
	conditions := []string{"d.deleted_at IS NULL"}
	var args []any
	if len(options.Brands) > 0 {
		args = append(args, options.Brands)
		conditions = append(conditions, "b.deleted_at IS NULL", "b.name = ANY($1::text[])")
	}
	if len(options.States) > 0 {
		args = append(args, options.States)
		conditions = append(conditions, fmt.Sprintf("d.state = ANY($%d::text[]::device_state[])", len(args)))
	}
	if options.Search != "" {
		args = append(args, options.Search)
		const document = "to_tsvector('simple', d.name || ' ' || b.name)"
		conditions = append(conditions, fmt.Sprintf("%s @@ plainto_tsquery('simple', $%d)", document, len(args)))
	}
	if options.Before != nil {
		boundary := fmt.Sprintf("(d.created_at, d.id) < ($%d, $%d)", len(args)+1, len(args)+2)
		conditions = append(conditions, boundary)
		args = append(args, options.Before.CreatedAt, options.Before.ID)
	}
	args = append(args, options.Limit)
	query := "SELECT " + columns + devicesWithBrand + " WHERE " + strings.Join(conditions, " AND ") +
		fmt.Sprintf(" ORDER BY d.created_at DESC, d.id DESC LIMIT $%d", len(args))
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, dbError(err)
	}
	devices, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (device.Device, error) { return scan(row) })
	return devices, dbError(err)
}

func (r *Repository) Update(ctx context.Context, id string, change func(device.Device) (device.Device, error)) (device.Device, bool, error) {
	var updated device.Device
	var brandCreated bool
	err := r.mutate(ctx, id, func(tx pgx.Tx, current device.Device) error {
		candidate, err := change(current)
		if err != nil {
			return err
		}
		updated = current
		if candidate == current {
			return nil
		}
		var brandID *int64
		if candidate.Brand != current.Brand {
			id, created, err := ensureActiveBrand(ctx, tx, candidate.Brand)
			if err != nil {
				return err
			}
			brandID = &id
			brandCreated = created
		}
		updated, err = scan(tx.QueryRow(ctx, "UPDATE devices SET name = $2, brand_id = COALESCE($3, brand_id), state = $4, updated_at = statement_timestamp() WHERE id = $1 RETURNING "+mutationColumns,
			id, candidate.Name, brandID, candidate.State))
		return err
	})
	if err != nil {
		return device.Device{}, false, err
	}
	return updated, brandCreated, nil
}

func (r *Repository) Delete(ctx context.Context, id string, check func(device.Device) error) error {
	return r.mutate(ctx, id, func(tx pgx.Tx, current device.Device) error {
		if err := check(current); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE devices SET deleted_at = statement_timestamp(), updated_at = statement_timestamp() WHERE id = $1", id)
		return dbError(err)
	})
}

func (r *Repository) mutate(ctx context.Context, id string, change func(pgx.Tx, device.Device) error) error {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return dbError(err)
	}
	defer func() {
		// Request cancellation must not prevent releasing a locked row.
		cleanup, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = tx.Rollback(cleanup)
	}()
	const lockDevice = "SELECT brand_id FROM devices WHERE id = $1 AND deleted_at IS NULL FOR NO KEY UPDATE"
	var brandID int64
	if err := tx.QueryRow(ctx, lockDevice, id).Scan(&brandID); err != nil {
		return dbError(err)
	}
	if err := tx.QueryRow(ctx, "SELECT id FROM brands WHERE id = $1 FOR SHARE", brandID).Scan(&brandID); err != nil {
		return dbError(err)
	}
	// The brand share lock also conflicts with renames that update a non-key column.
	// Read after both locks so validation sees the latest committed brand name.
	current, err := scan(tx.QueryRow(ctx, activeDeviceByID, id))
	if err != nil {
		return err
	}
	if err := change(tx, current); err != nil {
		return err
	}
	// A commit error can have an ambiguous outcome. Do not retry it.
	return dbError(tx.Commit(ctx))
}

func scan(row pgx.Row) (device.Device, error) {
	var d device.Device
	if err := row.Scan(&d.ID, &d.Name, &d.Brand, &d.State, &d.CreatedAt); err != nil {
		return device.Device{}, dbError(err)
	}
	d.CreatedAt = d.CreatedAt.UTC()
	return d, nil
}

func dbError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return device.ErrNotFound
	}
	var connect *pgconn.ConnectError
	var network net.Error
	var pg *pgconn.PgError
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) ||
		errors.As(err, &connect) || errors.As(err, &network) ||
		(errors.As(err, &pg) && (strings.HasPrefix(pg.Code, "08") || pg.Code == "57P01" || pg.Code == "57P02" || pg.Code == "57P03")) {
		return fmt.Errorf("%w: %w", device.ErrUnavailable, err)
	}
	return err
}
