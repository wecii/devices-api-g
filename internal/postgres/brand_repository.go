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
	return scanBrand(r.pool.QueryRow(ctx, "UPDATE brands SET name = $2 WHERE id = $1 RETURNING id, name", id, name))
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
