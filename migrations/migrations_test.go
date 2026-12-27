package migrations_test

import (
	"context"
	"io/fs"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/jm96441n/movieswithfriends/migrations"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestMigrations_GoDownAndUpAgain(t *testing.T) {
	t.Parallel()

	const schema = "migrations_down_and_up"

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, schema)
	t.Cleanup(connPool.Close)

	db := stdlib.OpenDBFromPool(connPool)
	t.Cleanup(func() { _ = db.Close() })

	migrationsFS, err := fs.Sub(migrations.MigrationsFS, "migrations")
	testhelpers.Ok(t, err, "failed to open migrations")

	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrationsFS)
	testhelpers.Ok(t, err, "failed to create goose provider")

	migrated := schemaObjects(ctx, t, connPool, schema)
	testhelpers.Assert(t, len(migrated) > 0, "expected the migrations to create objects in schema %s", schema)

	_, err = provider.DownTo(ctx, 0)
	testhelpers.Ok(t, err, "failed to migrate down")

	left := schemaObjects(ctx, t, connPool, schema)
	testhelpers.Assert(t, len(left) == 0, "expected nothing left after migrating down, got %v", left)

	_, err = provider.Up(ctx)
	testhelpers.Ok(t, err, "failed to migrate up again")

	testhelpers.Equals(t, migrated, schemaObjects(ctx, t, connPool, schema))
}

// schemaObjects lists the tables, indexes, sequences, types and functions in the schema, except for those that belong to
// goose's version table.
func schemaObjects(ctx context.Context, t *testing.T, connPool *pgxpool.Pool, schema string) []string {
	t.Helper()

	rows, err := connPool.Query(ctx, `
		SELECT object FROM (
			SELECT 'relation ' || relname AS object FROM pg_class WHERE relnamespace = to_regnamespace($1)
			UNION ALL
			SELECT 'type ' || typname FROM pg_type WHERE typnamespace = to_regnamespace($1)
			UNION ALL
			SELECT 'function ' || proname FROM pg_proc WHERE pronamespace = to_regnamespace($1)
		) objects
		WHERE object NOT LIKE '%goose\_db\_version%'
		ORDER BY object`, schema)
	testhelpers.Ok(t, err, "failed to query schema objects")

	objects, err := pgx.CollectRows(rows, pgx.RowTo[string])
	testhelpers.Ok(t, err, "failed to read schema objects")

	return objects
}
