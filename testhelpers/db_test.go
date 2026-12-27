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
