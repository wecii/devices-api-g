package migrations

import (
	"context"
	_ "embed"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

//go:embed 001_create_devices.sql
var initialSchema string

var versions = []struct {
	number int
	sql    string
}{
	{1, initialSchema},
}

var ErrSchemaMismatch = errors.New("incompatible devices database schema; see the technical guide for resetting the local database")

func Apply(ctx context.Context, conn *pgx.Conn) error {
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(70158001)"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS devices_schema_versions (version INTEGER PRIMARY KEY)"); err != nil {
			return err
		}
		for _, migration := range versions {
			var applied bool
			err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM devices_schema_versions WHERE version = $1)", migration.number).Scan(&applied)
			if err != nil {
				return err
			}
			if applied {
				continue
			}
			if _, err := tx.Exec(ctx, migration.sql); err != nil {
				return schemaError(err)
			}
			if _, err := tx.Exec(ctx, "INSERT INTO devices_schema_versions (version) VALUES ($1)", migration.number); err != nil {
				return err
			}
		}
		const schemaProbe = `
			SELECT d.brand_id, d.updated_at, d.deleted_at, b.name, b.created_at, b.updated_at, b.deleted_at
			FROM devices d JOIN brands b ON b.id = d.brand_id
			LIMIT 0`
		_, err := tx.Exec(ctx, schemaProbe)
		return schemaError(err)
	})
}

func schemaError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "42P01" || pgErr.Code == "42703") {
		return ErrSchemaMismatch
	}
	return err
}
