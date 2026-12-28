package testhelpers_test

import (
	"testing"

	"github.com/jm96441n/movieswithfriends/testhelpers"
)

// The subtests run in parallel so that the race detector covers concurrent migrations.
func TestSetupConnPool_MigratesOwnSchema(t *testing.T) {
	t.Parallel()

	for _, schema := range []string{"testhelpers_db_first_schema", "testhelpers_db_second_schema", "testhelpers_db_third_schema"} {
		t.Run(schema, func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			connPool := testhelpers.SetupConnPool(ctx, t, schema)
			t.Cleanup(connPool.Close)

			for _, table := range []string{"goose_db_version", "profiles", "parties"} {
				var inSchema, inPublic bool
				err := connPool.QueryRow(ctx,
					"SELECT to_regclass($1) IS NOT NULL, to_regclass($2) IS NOT NULL", schema+"."+table, "public."+table,
				).Scan(&inSchema, &inPublic)
				testhelpers.Ok(t, err, "failed to look up table")
				testhelpers.Assert(t, inSchema, "expected table %s in schema %s", table, schema)
				testhelpers.Assert(t, !inPublic, "expected no table %s in the public schema", table)
			}
		})
	}
}

// Running the tests with -count sets up the same schema name again.
func TestSetupConnPool_StartsEmptyWhenRepeated(t *testing.T) {
	t.Parallel()

	const schema = "testhelpers_db_repeated_schema"

	for _, run := range []string{"first", "second"} {
		t.Run(run, func(t *testing.T) {
			ctx := t.Context()
			connPool := testhelpers.SetupConnPool(ctx, t, schema)

			var parties int
			err := connPool.QueryRow(ctx, "SELECT count(*) FROM parties").Scan(&parties)
			testhelpers.Ok(t, err, "failed to count parties")
			testhelpers.Equals(t, 0, parties)

			_, err = connPool.Exec(ctx, "INSERT INTO parties (name, short_id) VALUES ('Party', 'abcdef')")
			testhelpers.Ok(t, err, "failed to insert party")
		})
	}

	connPool := testhelpers.SetupConnPool(t.Context(), t, "testhelpers_db_after_repeated_schema")
	var exists bool
	err := connPool.QueryRow(t.Context(), "SELECT to_regnamespace($1) IS NOT NULL", schema).Scan(&exists)
	testhelpers.Ok(t, err, "failed to look up schema")
	testhelpers.Assert(t, !exists, "expected schema %s to be dropped", schema)
}

func TestCleanupAndResetDB_MixedCaseSchemaName(t *testing.T) {
	t.Parallel()

	const schema = "testhelpers_db_mixedCase_schema"

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, schema)
	_, err := connPool.Exec(ctx, "INSERT INTO parties (name, short_id) VALUES ('Party', 'abcdef')")
	testhelpers.Ok(t, err, "failed to insert party")

	testhelpers.CleanupAndResetDB(ctx, t, connPool, schema)

	var parties int
	err = connPool.QueryRow(ctx, "SELECT count(*) FROM parties").Scan(&parties)
	testhelpers.Ok(t, err, "failed to count parties")
	testhelpers.Equals(t, 0, parties)
}
