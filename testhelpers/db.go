package testhelpers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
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

// getDBContainer starts the container that all tests of a package share. It keeps a start error as well, so that every test
// can report it without trying the slow start again.
var getDBContainer = sync.OnceValues(startDBContainer)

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

	container, err := getDBContainer()
	if err != nil {
		t.Fatalf("failed to set up db container: %v", err)
	}

	err = execInTestDB(ctx, container, "CREATE SCHEMA "+schemaName)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// The test's own context is already canceled during cleanup.
		dropCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		Ok(t, execInTestDB(dropCtx, container, "DROP SCHEMA "+schemaName+" CASCADE"), "failed to drop schema %s", schemaName)
	})

	connString, err := container.ConnectionString(ctx, "sslmode=disable", fmt.Sprintf("search_path=%s", schemaName))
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
func execInTestDB(ctx context.Context, container *postgres.PostgresContainer, statement string) (err error) {
	connString, err := container.ConnectionString(ctx, "sslmode=disable")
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

// startDBContainer does not take the context of a test, because the end of that test must not stop the start for the others.
func startDBContainer() (*postgres.PostgresContainer, error) {
	// Long enough to pull the image.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	container, err := postgres.Run(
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
	if err != nil {
		// A container that started but did not become ready is returned with the error.
		return nil, errors.Join(err, testcontainers.TerminateContainer(container))
	}
	return container, nil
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

// InsertInvitation inserts an invitation without looking up who has the email, and returns its ID. idProfile is nil for an
// invitation that belongs to no profile.
func InsertInvitation(ctx context.Context, t *testing.T, conn *pgxpool.Pool, idParty int, idProfile *int, email string) int {
	t.Helper()

	var id int
	err := conn.QueryRow(ctx, "insert into invitations (id_party, id_profile, email) values ($1, $2, $3) returning id_invitation", idParty, idProfile, email).Scan(&id)
	Ok(t, err, "failed to insert invitation")
	return id
}

// WaitForDBLog waits until the log of the Postgres server contains the text, and returns the log. All tests of the package
// and all runs with -count share the server, so the text has to be unique to the run.
func WaitForDBLog(ctx context.Context, t *testing.T, text string) string {
	t.Helper()

	container, err := getDBContainer()
	Ok(t, err, "failed to set up db container")

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		log, err := readDBLog(ctx, container)
		Ok(t, err, "failed to read the db log")
		if strings.Contains(log, text) {
			return log
		}
	}
	t.Fatalf("expected the db log to contain %q", text)
	return ""
}

func readDBLog(ctx context.Context, container *postgres.PostgresContainer) (log string, err error) {
	reader, err := container.Logs(ctx)
	if err != nil {
		return "", err
	}
	defer func() {
		err = errors.Join(err, reader.Close())
	}()

	content, err := io.ReadAll(reader)
	return string(content), err
}

// maxLockWait is long because a busy machine can take many seconds to hash the passwords that some callers need before they
// reach the lock.
const maxLockWait = time.Minute

// WaitForBlockedBy waits until a connection waits for a lock that the connection with the given process ID holds, and
// returns the process ID of the waiting one. If none does within maxLockWait or before ctx ends, the test fails but goes
// on. Advisory locks are shared by all schemas, so the waiting connection can belong to another test if that uses the same
// lock.
func WaitForBlockedBy(ctx context.Context, t *testing.T, conn *pgxpool.Pool, holder uint32) uint32 {
	t.Helper()

	start := time.Now()
	for ; time.Since(start) < maxLockWait; time.Sleep(10 * time.Millisecond) {
		var pids []int32
		err := conn.QueryRow(ctx,
			"select coalesce(array_agg(pid), '{}') from pg_stat_activity where $1::int = any(pg_blocking_pids(pid))", int32(holder),
		).Scan(&pids)
		if ctx.Err() != nil {
			// The error of the query would hide that no connection waited.
			break
		}
		Ok(t, err, "failed to get blocked connections")
		if len(pids) > 0 {
			return uint32(pids[0])
		}
	}
	t.Errorf("expected a connection to wait for connection %d, but none did within %s", holder, time.Since(start).Round(time.Millisecond))
	return 0
}
