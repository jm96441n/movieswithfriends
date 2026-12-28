package testhelpers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

var (
	containerOnce   = &sync.Once{}
	testContainerDB *postgres.PostgresContainer
)

// Postgres cuts longer identifiers short, which could make two schema names the same.
const maxIdentifierBytes = 63

// SetupConnPool returns a pool that uses a new, migrated schema. When the test ends, the pool is closed and the schema is
// dropped, so that the test can run again with -count. Setup fails if another running test uses the same schema name, or
// if the name is longer than Postgres allows.
func SetupConnPool(ctx context.Context, t *testing.T, schemaName string) *pgxpool.Pool {
	t.Helper()

	if len(schemaName) > maxIdentifierBytes {
		t.Fatalf("schema name %s is longer than %d bytes", schemaName, maxIdentifierBytes)
	}

	setupDBContainer(ctx, t)

	err := execInTestDB(ctx, "CREATE SCHEMA "+schemaName)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// The test's own context is already canceled during cleanup.
		dropCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		Ok(t, execInTestDB(dropCtx, "DROP SCHEMA "+schemaName+" CASCADE"), "failed to drop schema %s", schemaName)
	})

	connString, err := testContainerDB.ConnectionString(ctx, "sslmode=disable", fmt.Sprintf("search_path=%s", schemaName))
	if err != nil {
		t.Fatal(err)
	}

	err = runMigrations(ctx, connString)
	if err != nil {
		t.Fatal(err)
	}

	pool, err := pgxpool.New(ctx, connString)
	if err != nil {
		t.Fatal(err)
	}
	// Cleanups run last to first, so this closes the pool before the schema is dropped.
	t.Cleanup(pool.Close)

	return pool
}

// execInTestDB runs the statement on its own connection, which is not tied to the schema of a test.
func execInTestDB(ctx context.Context, statement string) (err error) {
	connString, err := testContainerDB.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return err
	}

	db, err := sql.Open("pgx", connString)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, db.Close())
	}()

	_, err = db.ExecContext(ctx, statement)
	return err
}

func setupDBContainer(ctx context.Context, t *testing.T) {
	var err error
	containerOnce.Do(func() {
		testContainerDB, err = postgres.Run(
			ctx,
			"postgres:bullseye",
			postgres.WithDatabase("movieswithfriends"),
			postgres.WithUsername("postgres"),
			postgres.WithPassword("postgres"),
			postgres.WithSQLDriver("pgx"),
			testcontainers.WithWaitStrategy(
				wait.ForLog("database system is ready to accept connections").
					WithOccurrence(2).WithStartupTimeout(10*time.Second)),
		)
		Ok(t, err, "failed to setup db container")
	})
}

// runMigrations uses a goose provider because goose's package-level functions share global state, which parallel tests
// would race on.
func runMigrations(ctx context.Context, connString string) (err error) {
	path, err := os.Getwd()
	if err != nil {
		return err
	}

	db, err := sql.Open("pgx", connString)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, db.Close())
	}()

	provider, err := goose.NewProvider(goose.DialectPostgres, db, os.DirFS(getMigrationPath(path)))
	if err != nil {
		return err
	}

	_, err = provider.Up(ctx)
	return err
}

// recurse up the current path until you hit the root of the module which is where the migrations are stored
func getMigrationPath(path string) string {
	_, err := os.Stat(filepath.Join(path, "go.mod"))

	if err == nil {
		return filepath.Join(path, "migrations", "migrations")
	}

	if path == "/" {
		panic("went too far!")
	}

	return getMigrationPath(filepath.Dir(path))
}

// CleanupAndResetDB empties all tables in the schema. Postgres stores the unquoted names that SetupConnPool uses in lower
// case, so the lookup has to do the same.
func CleanupAndResetDB(ctx context.Context, t *testing.T, testConn *pgxpool.Pool, schemaName string) {
	t.Helper()
	t.Log("Cleaning up and resetting db")
	// this truncates all tables, using the snapshot restore functionality from testcontainers was causing connection drop errors between tests
	_, err := testConn.Exec(ctx, fmt.Sprintf(`DO $$ 
DECLARE 
    r RECORD;
BEGIN
    -- Disable foreign key checks temporarily
    SET CONSTRAINTS ALL DEFERRED;
    
    FOR r IN (SELECT tablename FROM pg_tables WHERE schemaname = lower('%s')) LOOP
        EXECUTE 'TRUNCATE TABLE ' || quote_ident(r.tablename) || ' CASCADE';
    END LOOP;
END $$;`, schemaName))
	Ok(t, err, "failed to truncate test db")
}
