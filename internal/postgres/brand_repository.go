package postgres

import (
	"context"
	"errors"

	"devices-api/internal/device"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func (r *Repository) ListBrands(ctx context.Context) ([]device.Brand, error) {
	rows, err := r.pool.Query(ctx, "SELECT id, name FROM brands WHERE deleted_at IS NULL ORDER BY name")
	if err != nil {
		return nil, brandError(err)
	}
	brands, err := pgx.CollectRows(rows, pgx.RowToStructByPos[device.Brand])
	return brands, brandError(err)
}

func (r *Repository) CreateBrand(ctx context.Context, name string) (device.Brand, error) {
	return scanBrand(r.pool.QueryRow(ctx, "INSERT INTO brands (name) VALUES ($1) RETURNING id, name", name))
}

const activeBrandByID = "SELECT id, name FROM brands WHERE id = $1 AND deleted_at IS NULL"

func (r *Repository) GetBrand(ctx context.Context, id int64) (device.Brand, error) {
	return scanBrand(r.pool.QueryRow(ctx, activeBrandByID, id))
}

func (r *Repository) UpdateBrand(ctx context.Context, id int64, name string) (device.Brand, bool, error) {
	var updated device.Brand
	var changed bool
	err := pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		current, err := scanBrand(tx.QueryRow(ctx, activeBrandByID+" FOR UPDATE", id))
		if err != nil {
			return err
		}
		if current.Name == name {
			// A no-op must not depend on, or modify, anything else.
			updated = current
			return nil
		}
		// Read after acquiring the lock so device writes that held it are visible.
		var inUse bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM devices WHERE brand_id = $1 AND state = 'in-use' AND deleted_at IS NULL)", id).Scan(&inUse); err != nil {
			return err
		}
		if inUse {
			return device.ErrBrandInUse
		}
		updated, err = scanBrand(tx.QueryRow(ctx, "UPDATE brands SET name = $2, updated_at = statement_timestamp() WHERE id = $1 RETURNING id, name", id, name))
		changed = err == nil
		return err
	})
	if err != nil {
		return device.Brand{}, false, brandError(err)
	}
	return updated, changed, nil
}

func (r *Repository) DeleteBrand(ctx context.Context, id int64) error {
	err := pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if _, err := scanBrand(tx.QueryRow(ctx, activeBrandByID+" FOR UPDATE", id)); err != nil {
			return err
		}

		// Device writes take a conflicting brand lock before adding a reference.
		var referenced bool
		const hasDevices = "SELECT EXISTS (SELECT 1 FROM devices WHERE brand_id = $1 AND deleted_at IS NULL)"
		if err := tx.QueryRow(ctx, hasDevices, id).Scan(&referenced); err != nil {
			return err
		}
		if referenced {
			return device.ErrBrandReferenced
		}
		_, err := tx.Exec(ctx, "UPDATE brands SET deleted_at = statement_timestamp(), updated_at = statement_timestamp() WHERE id = $1", id)
		return err
	})
	return brandError(err)
}

func scanBrand(row pgx.Row) (device.Brand, error) {
	var brand device.Brand
	err := row.Scan(&brand.ID, &brand.Name)
	return brand, brandError(err)
}

func brandError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return device.ErrBrandNotFound
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "23505":
			return device.ErrBrandExists
		case "23503":
			return device.ErrBrandReferenced
		}
	}
	return dbError(err)
}
