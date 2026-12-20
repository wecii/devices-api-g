package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

func (r *Repository) ReadDemoTable(ctx context.Context, table string, limit int, offset int64) ([]string, [][]*string, error) {
	var query string
	switch table {
	case "devices":
		query = `SELECT id::text AS id, name, brand_id::text AS brand_id, state::text AS state,
			(created_at AT TIME ZONE 'UTC')::text AS created_at,
			(updated_at AT TIME ZONE 'UTC')::text AS updated_at,
			(deleted_at AT TIME ZONE 'UTC')::text AS deleted_at
			FROM devices ORDER BY id LIMIT $1 OFFSET $2`
	case "brands":
		query = `SELECT id::text AS id, name,
			(created_at AT TIME ZONE 'UTC')::text AS created_at,
			(updated_at AT TIME ZONE 'UTC')::text AS updated_at,
			(deleted_at AT TIME ZONE 'UTC')::text AS deleted_at
			FROM brands ORDER BY id LIMIT $1 OFFSET $2`
	default:
		return nil, nil, fmt.Errorf("unsupported demo table %q", table)
	}
	rows, err := r.pool.Query(ctx, query, limit, offset)
	if err != nil {
		return nil, nil, dbError(err)
	}
	columns := make([]string, 0, len(rows.FieldDescriptions()))
	for _, field := range rows.FieldDescriptions() {
		columns = append(columns, field.Name)
	}
	records, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) ([]*string, error) {
		values := make([]*string, len(columns))
		destinations := make([]any, len(columns))
		for i := range values {
			destinations[i] = &values[i]
		}
		return values, row.Scan(destinations...)
	})
	return columns, records, dbError(err)
}
