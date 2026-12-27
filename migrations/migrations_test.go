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

	provider := newProvider(t, connPool)

	migrated := schemaObjects(ctx, t, connPool, schema)
	testhelpers.Assert(t, len(migrated) > 0, "expected the migrations to create objects in schema %s", schema)

	assertPublicSchemaEmpty(ctx, t, connPool)

	_, err := provider.DownTo(ctx, 0)
	testhelpers.Ok(t, err, "failed to migrate down")

	left := schemaObjects(ctx, t, connPool, schema)
	testhelpers.Assert(t, len(left) == 0, "expected nothing left after migrating down, got %v", left)

	assertPublicSchemaEmpty(ctx, t, connPool)

	_, err = provider.Up(ctx)
	testhelpers.Ok(t, err, "failed to migrate up again")

	testhelpers.Equals(t, migrated, schemaObjects(ctx, t, connPool, schema))
}

func TestMigrations_GoingDownRestoresPartyOwner(t *testing.T) {
	t.Parallel()

	const (
		schema = "migrations_restore_party_owner"
		// addOwnerIDToParties is the version before the one that drops party_members.owner.
		addOwnerIDToParties = 20250216131137
	)

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, schema)
	t.Cleanup(connPool.Close)

	var ownerID, memberID, partyID int
	const insertProfile = "INSERT INTO profiles (first_name, last_name) VALUES ($1, 'Test') RETURNING id_profile"
	err := connPool.QueryRow(ctx, insertProfile, "Owner").Scan(&ownerID)
	testhelpers.Ok(t, err, "failed to insert owner")
	err = connPool.QueryRow(ctx, insertProfile, "Member").Scan(&memberID)
	testhelpers.Ok(t, err, "failed to insert member")
	err = connPool.QueryRow(ctx, "INSERT INTO parties (name, id_owner) VALUES ('Party', $1) RETURNING id_party", ownerID).Scan(&partyID)
	testhelpers.Ok(t, err, "failed to insert party")
	_, err = connPool.Exec(ctx, "INSERT INTO party_members (id_party, id_member) VALUES ($1, $2), ($1, $3)", partyID, ownerID, memberID)
	testhelpers.Ok(t, err, "failed to insert party members")

	_, err = newProvider(t, connPool).DownTo(ctx, addOwnerIDToParties)
	testhelpers.Ok(t, err, "failed to migrate down")

	rows, err := connPool.Query(ctx, "SELECT id_member FROM party_members WHERE owner AND id_party = $1", partyID)
	testhelpers.Ok(t, err, "failed to query owners")
	owners, err := pgx.CollectRows(rows, pgx.RowTo[int])
	testhelpers.Ok(t, err, "failed to read owners")
	testhelpers.Equals(t, []int{ownerID}, owners)
}

// assertPublicSchemaEmpty checks that every migration stays in the schema it runs in. Otherwise tests running in parallel
// would affect each other.
func assertPublicSchemaEmpty(ctx context.Context, t *testing.T, connPool *pgxpool.Pool) {
	t.Helper()

	objects := schemaObjects(ctx, t, connPool, "public")
	testhelpers.Assert(t, len(objects) == 0, "expected nothing in the public schema, got %v", objects)
}

func newProvider(t *testing.T, connPool *pgxpool.Pool) *goose.Provider {
	t.Helper()

	db := stdlib.OpenDBFromPool(connPool)
	t.Cleanup(func() { _ = db.Close() })

	migrationsFS, err := fs.Sub(migrations.MigrationsFS, "migrations")
	testhelpers.Ok(t, err, "failed to open migrations")

	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrationsFS)
	testhelpers.Ok(t, err, "failed to create goose provider")

	return provider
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
