package postgres

import (
	"context"
	"errors"

	"devices-api/internal/device"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func (r *Repository) ListBrands(ctx context.Context) ([]device.Brand, error) {
	rows, err := r.pool.Query(ctx, "SELECT id, name FROM brands ORDER BY name")
	if err != nil {
		return nil, brandError(err)
	}
	brands, err := pgx.CollectRows(rows, pgx.RowToStructByPos[device.Brand])
	return brands, brandError(err)
}

func (r *Repository) CreateBrand(ctx context.Context, name string) (device.Brand, error) {
	return scanBrand(r.pool.QueryRow(ctx, "INSERT INTO brands (name) VALUES ($1) RETURNING id, name", name))
}

func (r *Repository) GetBrand(ctx context.Context, id int64) (device.Brand, error) {
	return scanBrand(r.pool.QueryRow(ctx, "SELECT id, name FROM brands WHERE id = $1", id))
}

func (r *Repository) UpdateBrand(ctx context.Context, id int64, name string) (device.Brand, error) {
	var updated device.Brand
	err := pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT 1 FROM brands WHERE id = $1 FOR UPDATE", id).Scan(new(int)); err != nil {
			return err
		}
		// Read after acquiring the lock so device writes that held it are visible.
		var inUse bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM devices WHERE brand_id = $1 AND state = 'in-use' AND deleted_at IS NULL)", id).Scan(&inUse); err != nil {
			return err
		}
		if inUse {
			return device.ErrBrandInUse
		}
		var err error
		updated, err = scanBrand(tx.QueryRow(ctx, "UPDATE brands SET name = $2 WHERE id = $1 RETURNING id, name", id, name))
		return err
	})
	if err != nil {
		return device.Brand{}, brandError(err)
	}
	return updated, nil
}

func (r *Repository) DeleteBrand(ctx context.Context, id int64) error {
	result, err := r.pool.Exec(ctx, "DELETE FROM brands WHERE id = $1", id)
	if err != nil {
		return brandError(err)
	}
	if result.RowsAffected() == 0 {
		return device.ErrBrandNotFound
	}
	return nil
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
