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

func (r *Repository) Create(ctx context.Context, d device.Device) (device.Device, error) {
	var created device.Device
	err := pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		brandID, err := resolveBrand(ctx, tx, d.Brand)
		if err != nil {
			return err
		}
		created, err = scan(tx.QueryRow(ctx, "INSERT INTO devices (id, name, brand_id, state) VALUES ($1, $2, $3, $4) RETURNING "+mutationColumns,
			d.ID, d.Name, brandID, d.State))
		return err
	})
	if err != nil {
		return device.Device{}, dbError(err)
	}
	return created, nil
}

func resolveBrand(ctx context.Context, tx pgx.Tx, name string) (int64, error) {
	for {
		var id int64
		// Keep the resolved name and row stable through the device write.
		err := tx.QueryRow(ctx, "SELECT id FROM brands WHERE name = $1 FOR KEY SHARE", name).Scan(&id)
		if !errors.Is(err, pgx.ErrNoRows) {
			return id, dbError(err)
		}
		err = tx.QueryRow(ctx, "INSERT INTO brands (name) VALUES ($1) ON CONFLICT (name) DO NOTHING RETURNING id", name).Scan(&id)
		if !errors.Is(err, pgx.ErrNoRows) {
			return id, dbError(err)
		}
		// A concurrent insert won. Resolve it in a fresh statement snapshot.
	}
}

func (r *Repository) Get(ctx context.Context, id string) (device.Device, error) {
	return scan(r.pool.QueryRow(ctx, activeDeviceByID, id))
}

func (r *Repository) List(ctx context.Context, options device.ListOptions) (device.Page, error) {
	conditions := []string{"d.deleted_at IS NULL"}
	var args []any
	if options.Brand != "" {
		args = append(args, options.Brand)
		conditions = append(conditions, "b.name = $1")
	}
	if options.State != "" {
		args = append(args, options.State)
		conditions = append(conditions, fmt.Sprintf("d.state = $%d", len(args)))
	}
	from := devicesWithBrand + " WHERE " + strings.Join(conditions, " AND ")
	page := device.Page{Items: []device.Device{}}

	// Use one snapshot for the count and the page, even when the offset returns no rows.
	err := pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT count(*)"+from, args...).Scan(&page.Total); err != nil {
			return err
		}
		if options.Offset >= page.Total {
			return nil
		}
		query := "SELECT " + columns + from + fmt.Sprintf(" ORDER BY d.created_at DESC, d.id DESC LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
		rows, err := tx.Query(ctx, query, append(args, options.Limit, options.Offset)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scan(rows)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, d)
		}
		return rows.Err()
	})
	if err != nil {
		return device.Page{}, dbError(err)
	}
	return page, nil
}

func (r *Repository) Update(ctx context.Context, id string, change func(device.Device) (device.Device, error)) (device.Device, error) {
	var updated device.Device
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
			id, err := resolveBrand(ctx, tx, candidate.Brand)
			if err != nil {
				return err
			}
			brandID = &id
		} else if candidate.State == device.InUse && current.State != device.InUse {
			// Serialize entering in-use with renaming the current brand.
			if err := tx.QueryRow(ctx, "SELECT b.id"+devicesWithBrand+" WHERE d.id = $1 FOR KEY SHARE OF b", id).Scan(new(int64)); err != nil {
				return dbError(err)
			}
		}
		updated, err = scan(tx.QueryRow(ctx, "UPDATE devices SET name = $2, brand_id = COALESCE($3, brand_id), state = $4 WHERE id = $1 RETURNING "+mutationColumns,
			id, candidate.Name, brandID, candidate.State))
		return err
	})
	if err != nil {
		return device.Device{}, err
	}
	return updated, nil
}

func (r *Repository) Delete(ctx context.Context, id string, check func(device.Device) error) error {
	return r.mutate(ctx, id, func(tx pgx.Tx, current device.Device) error {
		if err := check(current); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE devices SET deleted_at = statement_timestamp() WHERE id = $1", id)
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
	if err := tx.QueryRow(ctx, "SELECT 1 FROM devices WHERE id = $1 AND deleted_at IS NULL FOR UPDATE", id).Scan(new(int)); err != nil {
		return dbError(err)
	}
	// A writer may have committed a new brand while we waited for the device lock.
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
