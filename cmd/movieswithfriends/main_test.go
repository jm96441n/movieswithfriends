package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/grpc"

	"github.com/jm96441n/movieswithfriends/metrics"
	"github.com/jm96441n/movieswithfriends/migrations"
	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

// runMainEnv makes the test binary behave like the real one, so tests can check its exit code and output.
const runMainEnv = "MOVIESWITHFRIENDS_TEST_RUN_MAIN"

// panicEnv makes main panic during startup, when it generates a session key.
const panicEnv = "MOVIESWITHFRIENDS_TEST_PANIC"

type panickingReader struct{}

func (panickingReader) Read([]byte) (int, error) {
	password := os.Getenv("DB_MIGRATION_PASSWORD")
	panic(fmt.Sprintf("test panic, raw=%s escaped=%s userinfo=%s quoted=%s",
		password, url.QueryEscape(password), url.UserPassword("app", password), strings.Trim(strconv.Quote(password), `"`)))
}

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) != "" {
		if os.Getenv(panicEnv) != "" {
			rand.Reader = panickingReader{}
		}
		main()
		return
	}

	os.Exit(m.Run())
}

func TestFatalStartupErrors(t *testing.T) {
	t.Parallel()

	const missingEnvError = "DB_MIGRATION_USER is not set"

	tests := map[string]func(t *testing.T){
		"before telemetry is set up are logged to stdout": func(t *testing.T) {
			stdout, _ := runMain(t)
			assertLoggedOnce(t, stdout, "COLLECTOR_ENDPOINT is not set")
		},
		"after telemetry is set up reach the collector and stdout": func(t *testing.T) {
			collector, endpoint := startLogCollector(t)

			stdout, _ := runMain(t, "COLLECTOR_ENDPOINT="+endpoint)
			assertLoggedOnce(t, stdout, missingEnvError)

			assertCollectedOnce(t, collector, missingEnvError)
		},
		"exit in time when the collector never answers": func(t *testing.T) {
			// Connections are accepted by the kernel but never served.
			listener := listen(t)

			stdout, elapsed := runMain(t, "COLLECTOR_ENDPOINT="+listener.Addr().String())
			assertLoggedOnce(t, stdout, missingEnvError)
			assertLoggedOnce(t, stdout, "failed to shut down telemetry")

			if limit := telemetryShutdownTimeout + 5*time.Second; elapsed > limit {
				t.Fatalf("expected exit within %s, took %s", limit, elapsed)
			}
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t)
		})
	}
}

func TestStartupPanic(t *testing.T) {
	t.Parallel()

	const (
		// The stack must lead to the code that panicked, not just to where the panic was recovered.
		panickingFunc = "panickingReader.Read"
		wantMsg       = "panic: test panic, raw=[redacted] escaped=[redacted] userinfo=app:[redacted] quoted=[redacted]"
	)
	// One password starts with the other, and must still be hidden completely.
	env := []string{panicEnv + "=1", "DB_PASSWORD=hunter", `DB_MIGRATION_PASSWORD=hunter/2 "hunter`}

	tests := map[string]func(t *testing.T){
		"reaches the collector once, without secrets": func(t *testing.T) {
			t.Parallel()
			collector, endpoint := startLogCollector(t)

			stdout, _, _ := runMainExpectingExit(t, 2, append(env, "COLLECTOR_ENDPOINT="+endpoint)...)
			assertLoggedOnce(t, stdout, wantMsg)
			if strings.Contains(stdout, "hunter") {
				t.Fatalf("expected no password on stdout, got:\n%s", stdout)
			}

			count := 0
			for _, record := range collector.logRecords() {
				if strings.Contains(record.String(), "hunter") {
					t.Fatalf("expected no password in the exported logs, got %s", record)
				}
				if record.GetBody().GetStringValue() == wantMsg && strings.Contains(record.String(), panickingFunc) {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("expected the collector to receive %q with its stack once, got logs %q", wantMsg, collector.logBodies())
			}
		},
		"is printed to stderr when the collector never answers": func(t *testing.T) {
			t.Parallel()

			_, stderr, _ := runMainExpectingExit(t, 2, append(env, "COLLECTOR_ENDPOINT="+listen(t).Addr().String())...)
			if !strings.Contains(stderr, "panic: test panic") || !strings.Contains(stderr, panickingFunc) {
				t.Fatalf("expected the panic and its stack on stderr, got:\n%s", stderr)
			}
		},
	}

	for name, test := range tests {
		t.Run(name, test)
	}
}

func TestMissingConfigFailsBeforeConnectingToDatabase(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"DB_USERNAME":      "DB_USERNAME is not set",
		"DB_PASSWORD":      "DB_PASSWORD is not set",
		"DB_HOST":          ErrMissingDBHost.Error(),
		"DB_DATABASE_NAME": ErrMissingDBDatabaseName.Error(),
		"TMDB_API_KEY":     "TMDB_API_KEY is not set",
	}

	for missing, wantError := range tests {
		t.Run(missing, func(t *testing.T) {
			t.Parallel()

			_, collectorEndpoint := startLogCollector(t)
			database := listen(t)

			host, port, err := net.SplitHostPort(database.Addr().String())
			if err != nil {
				t.Fatalf("failed to split database address: %v", err)
			}

			// pgx falls back to PGHOST and PGPORT when the connection string has no host.
			env := []string{"COLLECTOR_ENDPOINT=" + collectorEndpoint, "PGHOST=" + host, "PGPORT=" + port}
			for key, value := range map[string]string{
				"DB_MIGRATION_USER":     "migrator",
				"DB_MIGRATION_PASSWORD": "password",
				"DB_USERNAME":           "app",
				"DB_PASSWORD":           "password",
				"DB_HOST":               database.Addr().String(),
				"DB_DATABASE_NAME":      "movieswithfriends",
				"TMDB_API_KEY":          "key",
			} {
				if key != missing {
					env = append(env, key+"="+value)
				}
			}

			stdout, _ := runMain(t, env...)
			assertLoggedOnce(t, stdout, wantError)
			assertNoConnection(t, database)
		})
	}
}

func TestSignalDuringStartup(t *testing.T) {
	t.Parallel()

	const stoppedMsg = "stopped during startup"

	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String()+" stops the app", func(t *testing.T) {
			t.Parallel()

			collector, endpoint := startLogCollector(t)
			cmd, stdout := startMainWaitingForTMDB(t, endpoint)

			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatalf("failed to send signal: %v", err)
			}
			output, readErr := io.ReadAll(stdout)
			if err := errors.Join(readErr, cmd.Wait()); err != nil {
				t.Fatalf("expected a clean exit, got %v\nstdout: %s", err, output)
			}

			assertLoggedOnce(t, string(output), stoppedMsg)
			if !slices.Contains(collector.logBodies(), stoppedMsg) {
				t.Fatalf("expected the collector to receive %q, got logs %q", stoppedMsg, collector.logBodies())
			}
		})
	}

	t.Run("a second signal kills the app", func(t *testing.T) {
		t.Parallel()

		// Flushing telemetry to a collector that never answers keeps the app busy after the first signal.
		cmd, stdout := startMainWaitingForTMDB(t, listen(t).Addr().String())

		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatalf("failed to send signal: %v", err)
		}
		for scanner := bufio.NewScanner(stdout); !strings.Contains(scanner.Text(), stoppedMsg); {
			if !scanner.Scan() {
				t.Fatalf("expected %q to be logged, got end of output: %v", stoppedMsg, scanner.Err())
			}
		}

		// The app stops handling signals just after it receives the first, so the next one could still be ignored.
		for cmd.Process.Signal(syscall.SIGTERM) == nil {
			var info syscall.WaitStatus
			if pid, err := syscall.Wait4(cmd.Process.Pid, &info, syscall.WNOHANG, nil); err != nil {
				t.Fatalf("failed to wait: %v", err)
			} else if pid != 0 {
				if !info.Signaled() || info.Signal() != syscall.SIGTERM {
					t.Fatalf("expected the app to be killed by the signal, got exit code %d", info.ExitStatus())
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("expected the app to be running until it was killed")
	})
}

func TestIsCancellation(t *testing.T) {
	t.Parallel()

	cause := errors.New("terminated signal received")
	canceled, cancel := context.WithCancelCause(t.Context())
	cancel(cause)

	tests := map[string]struct {
		ctx  context.Context
		err  error
		want bool
	}{
		"canceled":                     {canceled, fmt.Errorf("ping: %w", context.Canceled), true},
		"cause":                        {canceled, fmt.Errorf("ping: %w", cause), true},
		"other error after the signal": {canceled, errors.New("bad migration"), false},
		"canceled without a signal":    {t.Context(), context.Canceled, false},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := isCancellation(test.ctx, test.err); got != test.want {
				t.Fatalf("expected %t, got %t", test.want, got)
			}
		})
	}
}

func TestConnString(t *testing.T) {
	t.Parallel()

	type parts struct {
		username, password, host, dbname string
	}

	tests := map[string]parts{
		"plain": {"app", "password", "db:5433", "movies"},
	}
	for _, special := range []string{"@", ":", "/", "?", "#", "%", "%20", "+", " ", "é", "&", "=", "[", `"`, `\`} {
		value := "a" + special + "b"
		tests[fmt.Sprintf("username with %q", special)] = parts{value, "password", "db:5433", "movies"}
		tests[fmt.Sprintf("password with %q", special)] = parts{"app", value, "db:5433", "movies"}
		tests[fmt.Sprintf("database name with %q", special)] = parts{"app", "password", "db:5433", value}
	}

	for name, want := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			creds, err := newDBCreds(want.username, want.password)
			testhelpers.Ok(t, err, "failed to create credentials")
			config, err := pgxpool.ParseConfig(connString(want.host, want.dbname, creds))
			testhelpers.Ok(t, err, "failed to parse connection string")

			conn := config.ConnConfig
			host := net.JoinHostPort(conn.Host, strconv.Itoa(int(conn.Port)))
			testhelpers.Equals(t, want, parts{conn.User, conn.Password, host, conn.Database})
		})
	}
}

func TestConnString_Hosts(t *testing.T) {
	t.Parallel()

	tests := map[string][]string{
		"db:5433":                        {"db:5433"},
		"[::1]:5433":                     {"[::1]:5433"},
		"[fe80::1%25eth0]:5433":          {"[fe80::1%eth0]:5433"},
		"db1:5433,db2:5434":              {"db1:5433", "db2:5434"},
		"%2Fvar%2Frun%2Fpostgresql:5433": {"/var/run/postgresql:5433"},
	}

	for host, want := range tests {
		t.Run(host, func(t *testing.T) {
			t.Parallel()

			config, err := pgxpool.ParseConfig(connString(host, "movies", DBCreds{Username: "app", Password: "password"}))
			testhelpers.Ok(t, err, "failed to parse connection string")

			conn := config.ConnConfig
			got := []string{net.JoinHostPort(conn.Host, strconv.Itoa(int(conn.Port)))}
			for _, fallback := range conn.Fallbacks {
				got = append(got, net.JoinHostPort(fallback.Host, strconv.Itoa(int(fallback.Port))))
			}
			// Each host is tried with and without TLS.
			testhelpers.Equals(t, want, slices.Compact(got))
		})
	}
}

func TestInvalidDBHostErrorHidesPassword(t *testing.T) {
	t.Parallel()

	for _, password := range []string{"hunter", "hunter@hunter", "hunter:hunter", "hunter/hunter", "hunter?#hunter", "hunter%zz hunter+", `hunter'"\hunter`, "hunteréhunter"} {
		for _, host := range []string{"db:port", "db:99999", "db:1,db:port", "[::1", "d b", "db%zz"} {
			t.Run(password+" and "+host, func(t *testing.T) {
				t.Parallel()

				creds, err := newDBCreds("app", password)
				testhelpers.Ok(t, err, "failed to create credentials")

				_, poolErr := createConnPool(t.Context(), host, "movies", creds)
				migrateErr := runMigrations(t.Context(), slog.New(slog.DiscardHandler), host, "movies", creds, time.Second)
				for _, err := range []error{poolErr, migrateErr} {
					testhelpers.Assert(t, err != nil, "expected an error")
					testhelpers.Assert(t, !strings.Contains(err.Error(), "hunter"), "expected no password, got %v", err)
				}
			})
		}
	}
}

func TestRunMigrations_StopsWaitingForLock(t *testing.T) {
	t.Parallel()

	const (
		// beforeNormalizeEmails is the version before the one that normalizes emails.
		beforeNormalizeEmails = 20261227150000
		email                 = "Sam@Example.com"
		schema                = "main_migrations_lock"
	)

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, schema)
	migrationsFS, err := fs.Sub(migrations.MigrationsFS, "migrations")
	testhelpers.Ok(t, err, "failed to open migrations")
	db := stdlib.OpenDBFromPool(connPool)
	defer func() { _ = db.Close() }()
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrationsFS)
	testhelpers.Ok(t, err, "failed to create goose provider")
	_, err = provider.DownTo(ctx, beforeNormalizeEmails)
	testhelpers.Ok(t, err, "failed to migrate down")
	_, err = connPool.Exec(ctx, "INSERT INTO accounts (email, password) VALUES ($1, 'hash')", email)
	testhelpers.Ok(t, err, "failed to insert account")

	// This lock allows reading the versions but not adding one, so the first migration waits after making its changes.
	holder, err := connPool.Begin(ctx)
	testhelpers.Ok(t, err, "failed to begin")
	defer func() { _ = holder.Rollback(context.WithoutCancel(ctx)) }()
	_, err = holder.Exec(ctx, "LOCK TABLE goose_db_version IN SHARE MODE")
	testhelpers.Ok(t, err, "failed to lock versions")

	config := connPool.Config().ConnConfig
	host := net.JoinHostPort(config.Host, strconv.Itoa(int(config.Port)))
	creds := createMigrationRole(ctx, t, connPool, schema)
	run := func(ctx context.Context, timeout time.Duration) <-chan error {
		done := make(chan error, 1)
		go func() {
			done <- runMigrations(ctx, slog.New(slog.DiscardHandler), host, config.Database, creds, timeout)
		}()
		return done
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := run(runCtx, migrationTimeout)
	pid := testhelpers.WaitForBlockedBy(ctx, t, connPool, holder.Conn().PgConn().PID())
	cancel()
	err = receive(t, done)
	testhelpers.Assert(t, isCancellation(runCtx, err), "expected a cancellation, got %v", err)
	waitForDisconnect(ctx, t, connPool, pid)

	err = receive(t, run(ctx, 500*time.Millisecond))
	testhelpers.Assert(t, errors.Is(err, context.DeadlineExceeded), "expected a deadline error, got %v", err)

	testhelpers.Ok(t, holder.Rollback(ctx), "failed to release the lock")
	var got string
	testhelpers.Ok(t, connPool.QueryRow(ctx, "SELECT email FROM accounts").Scan(&got), "failed to get email")
	testhelpers.Equals(t, email, got)
	version, err := provider.GetDBVersion(ctx)
	testhelpers.Ok(t, err, "failed to get version")
	testhelpers.Equals(t, int64(beforeNormalizeEmails), version)

	testhelpers.Ok(t, receive(t, run(ctx, migrationTimeout)), "failed to migrate after the lock was released")
	testhelpers.Ok(t, connPool.QueryRow(ctx, "SELECT email FROM accounts").Scan(&got), "failed to get email")
	testhelpers.Equals(t, strings.ToLower(email), got)
	testhelpers.Ok(t, receive(t, run(ctx, migrationTimeout)), "failed to run without pending migrations")
}

// createMigrationRole creates a role that uses the schema by default, because runMigrations does not take one. Its name
// and password need escaping in a connection string.
func createMigrationRole(ctx context.Context, t *testing.T, connPool *pgxpool.Pool, schema string) DBCreds {
	t.Helper()

	creds, err := newDBCreds(schema+" @:/?#%+é", "p @:/?#%+é")
	testhelpers.Ok(t, err, "failed to create credentials")
	role := pgx.Identifier{creds.Username}.Sanitize()

	_, err = connPool.Exec(ctx, "CREATE ROLE "+role+" SUPERUSER LOGIN PASSWORD '"+creds.Password+"'")
	testhelpers.Ok(t, err, "failed to create role")
	t.Cleanup(func() {
		// The test's own context is already canceled during cleanup.
		dropCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		// The role owns what its migrations created.
		_, err := connPool.Exec(dropCtx, "REASSIGN OWNED BY "+role+" TO CURRENT_USER")
		testhelpers.Ok(t, err, "failed to reassign what the role owns")
		_, err = connPool.Exec(dropCtx, "DROP ROLE "+role)
		testhelpers.Ok(t, err, "failed to drop role")
	})
	_, err = connPool.Exec(ctx, "ALTER ROLE "+role+" SET search_path = "+schema)
	testhelpers.Ok(t, err, "failed to set the search path")

	return creds
}

// waitForDisconnect waits until the database has ended the connection with the given process ID, which also rolls back its
// transaction.
func waitForDisconnect(ctx context.Context, t *testing.T, connPool *pgxpool.Pool, pid uint32) {
	t.Helper()

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var connected bool
		err := connPool.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_stat_activity WHERE pid = $1::int)", int32(pid)).Scan(&connected)
		testhelpers.Ok(t, err, "failed to look for the connection")
		if !connected {
			return
		}
	}
	t.Fatalf("expected connection %d to be closed", pid)
}

func TestServeUntilDone(t *testing.T) {
	t.Parallel()

	type result struct {
		body string
		err  error
	}

	type running struct {
		addr     string
		release  chan struct{}
		response chan result
		served   chan error
	}

	// start serves one request, whose handler blocks until release is closed, and then tells the server to stop.
	start := func(t *testing.T, timeout time.Duration) running {
		t.Helper()

		started := make(chan struct{})
		listener := listen(t)
		r := running{
			addr:     listener.Addr().String(),
			release:  make(chan struct{}),
			response: make(chan result, 1),
			served:   make(chan error, 1),
		}
		server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			close(started)
			<-r.release
			_, _ = io.WriteString(w, "finished")
		})}

		ctx, stop := context.WithCancel(t.Context())
		t.Cleanup(stop)
		go func() { r.served <- serveUntilDone(ctx, slog.New(slog.DiscardHandler), server, listener, timeout) }()

		go func() {
			res, err := http.Get("http://" + r.addr)
			if err != nil {
				r.response <- result{err: err}
				return
			}
			defer func() { _ = res.Body.Close() }()
			body, err := io.ReadAll(res.Body)
			r.response <- result{body: string(body), err: err}
		}()

		receive(t, started)
		stop()

		return r
	}

	tests := map[string]func(t *testing.T){
		"finishes requests in flight and refuses new ones": func(t *testing.T) {
			r := start(t, 20*time.Second)

			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
				conn, err := net.Dial("tcp", r.addr)
				if err != nil {
					break
				}
				_ = conn.Close()
				if time.Now().After(deadline) {
					t.Fatal("expected new connections to be refused")
				}
			}

			select {
			case err := <-r.served:
				t.Fatalf("expected the server to wait for the request, but it returned %v", err)
			default:
			}

			close(r.release)
			if got := receive(t, r.response); got.err != nil || got.body != "finished" {
				t.Fatalf("expected the request to finish, got %+v", got)
			}
			if err := receive(t, r.served); err != nil {
				t.Fatalf("expected no error, got %v", err)
			}
		},
		"cuts off requests that outlast the timeout": func(t *testing.T) {
			r := start(t, 10*time.Millisecond)
			defer close(r.release)

			if err := receive(t, r.served); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected a deadline error, got %v", err)
			}
			if got := receive(t, r.response); got.err == nil {
				t.Fatalf("expected the request to be cut off, got %+v", got)
			}
		},
		"does not fail because of a connection without a request": func(t *testing.T) {
			listener := listen(t)
			accepted := make(chan struct{}, 1)
			server := &http.Server{
				ReadTimeout: readTimeout,
				ConnState: func(_ net.Conn, state http.ConnState) {
					if state == http.StateNew {
						accepted <- struct{}{}
					}
				},
			}

			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			served := make(chan error, 1)
			go func() {
				served <- serveUntilDone(ctx, slog.New(slog.DiscardHandler), server, listener, serverShutdownTimeout)
			}()

			conn, err := net.Dial("tcp", listener.Addr().String())
			if err != nil {
				t.Fatalf("failed to connect: %v", err)
			}
			defer func() { _ = conn.Close() }()

			receive(t, accepted)
			stop()
			if err := receive(t, served); err != nil {
				t.Fatalf("expected no error, got %v", err)
			}
		},
		"returns the error when serving fails": func(t *testing.T) {
			listener := listen(t)
			_ = listener.Close()

			err := serveUntilDone(t.Context(), slog.New(slog.DiscardHandler), &http.Server{}, listener, time.Second)
			if !errors.Is(err, net.ErrClosed) {
				t.Fatalf("expected %v, got %v", net.ErrClosed, err)
			}
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t)
		})
	}
}

func TestServeAndClosePool(t *testing.T) {
	t.Parallel()

	// newPool returns a pool that never connects, so it needs no database.
	newPool := func(t *testing.T) *pgxpool.Pool {
		t.Helper()

		connPool, err := pgxpool.New(t.Context(), "postgres://app:password@127.0.0.1:1/movies")
		testhelpers.Ok(t, err, "failed to create pool")
		t.Cleanup(connPool.Close)

		return connPool
	}

	assertClosed := func(t *testing.T, connPool *pgxpool.Pool) {
		t.Helper()

		// The error itself is defined in a package that only pgxpool uses.
		_, err := connPool.Acquire(t.Context())
		testhelpers.Assert(t, err != nil && err.Error() == "closed pool", "expected the pool to be closed, got %v", err)
	}

	// startAndStop sends one request, and tells the server to stop once the handler has started.
	startAndStop := func(t *testing.T, connPool *pgxpool.Pool, timeout time.Duration, release <-chan struct{}) <-chan error {
		t.Helper()

		started := make(chan struct{})
		addr := make(chan string, 1)
		server := &http.Server{
			Addr: "127.0.0.1:0",
			Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				close(started)
				<-release
			}),
			BaseContext: func(listener net.Listener) context.Context {
				addr <- listener.Addr().String()
				return context.Background()
			},
		}

		ctx, stop := context.WithCancel(t.Context())
		t.Cleanup(stop)
		served := make(chan error, 1)
		go func() { served <- serveAndClosePool(ctx, slog.New(slog.DiscardHandler), server, connPool, timeout) }()

		conn, err := net.Dial("tcp", receive(t, addr))
		testhelpers.Ok(t, err, "failed to connect")
		t.Cleanup(func() { _ = conn.Close() })
		_, err = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: app\r\n\r\n")
		testhelpers.Ok(t, err, "failed to send the request")

		receive(t, started)
		stop()

		return served
	}

	tests := map[string]func(t *testing.T){
		"closes the pool after a clean stop": func(t *testing.T) {
			connPool := newPool(t)
			release := make(chan struct{})
			close(release)

			err := receive(t, startAndStop(t, connPool, 20*time.Second, release))
			testhelpers.Ok(t, err, "expected a clean stop")
			assertClosed(t, connPool)
		},
		"returns an error and closes the pool when a request is cut off": func(t *testing.T) {
			connPool := newPool(t)
			release := make(chan struct{})
			defer close(release)

			err := receive(t, startAndStop(t, connPool, 10*time.Millisecond, release))
			testhelpers.Assert(t, errors.Is(err, context.DeadlineExceeded), "expected a deadline error, got %v", err)
			assertClosed(t, connPool)
		},
		"returns an error and closes the pool when the port is in use": func(t *testing.T) {
			connPool := newPool(t)
			server := &http.Server{Addr: listen(t).Addr().String()}

			// The context ends the test if the server starts after all.
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			err := serveAndClosePool(ctx, slog.New(slog.DiscardHandler), server, connPool, time.Second)
			testhelpers.Assert(t, errors.Is(err, syscall.EADDRINUSE), "expected %v, got %v", syscall.EADDRINUSE, err)
			assertClosed(t, connPool)
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t)
		})
	}
}

func TestNewHTTPServer_Timeouts(t *testing.T) {
	t.Parallel()

	server := newHTTPServer("", http.NotFoundHandler(), slog.New(slog.DiscardHandler), newStubTelemetry())

	testhelpers.Equals(t, readTimeout, server.ReadTimeout)
	testhelpers.Assert(t, server.ReadTimeout < serverShutdownTimeout,
		"expected the read timeout to be below %s, got %s", serverShutdownTimeout, server.ReadTimeout)
	testhelpers.Equals(t, 10*time.Second, server.WriteTimeout)
}

func TestNewHTTPServer_PrivateDataIsNotRecorded(t *testing.T) {
	t.Parallel()

	const (
		forwardedAddr = "203.0.113.7"
		clientAddr    = "198.51.100.8"
		peerAddr      = "192.0.2.9"
		peerPort      = "54321"
	)

	exporter := tracetest.NewInMemoryExporter()
	reader := sdkmetric.NewManualReader()
	telemetry := newStubTelemetry(sdktrace.WithSyncer(exporter))
	telemetry.meterProvider = sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	server := newHTTPServer("", http.NotFoundHandler(), slog.New(slog.DiscardHandler), telemetry)

	req := httptest.NewRequest(http.MethodPost, "/login?password=1Secret", strings.NewReader("a=b"))
	req.Header.Set("X-Forwarded-For", forwardedAddr)
	req.Header.Set("CF-Connecting-IP", clientAddr)
	req.RemoteAddr = net.JoinHostPort(peerAddr, peerPort)
	server.Handler.ServeHTTP(httptest.NewRecorder(), req)

	spans := exporter.GetSpans()
	testhelpers.Equals(t, 1, len(spans))
	points := requestDurations(t, reader)
	testhelpers.Equals(t, 1, len(points))

	recorded := fmt.Sprintf("%v %v %v", spans[0].Attributes, spans[0].Events, points[0].Attributes.ToSlice())
	for _, private := range []string{"1Secret", forwardedAddr, clientAddr, peerAddr, peerPort} {
		testhelpers.Assert(t, !strings.Contains(recorded, private), "expected telemetry not to contain %q, got %s", private, recorded)
	}
}

// TestNewHTTPServer_PanicLogHidesClientAddress uses a real connection, because net/http writes the log.
func TestNewHTTPServer_PanicLogHidesClientAddress(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	clientAddr := make(chan string, 1)
	handler := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		clientAddr <- r.RemoteAddr
		panic("broken handler")
	})
	server := newHTTPServer("", handler, slog.New(slog.NewJSONHandler(&buf, nil)), newStubTelemetry())

	listener := listen(t)
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+listener.Addr().String(), nil)
	testhelpers.Ok(t, err, "failed to create request")
	res, err := (&http.Transport{DisableKeepAlives: true}).RoundTrip(req)
	if err == nil {
		_ = res.Body.Close()
		t.Fatal("expected the panic to end the connection without a response")
	}

	// The connection is closed after the panic is logged, and Shutdown waits for that.
	testhelpers.Ok(t, server.Shutdown(t.Context()), "failed to shut down")
	testhelpers.Assert(t, errors.Is(receive(t, serveErr), http.ErrServerClosed), "expected the server to be closed")

	logged := buf.String()
	testhelpers.Assert(t, strings.Contains(logged, "http: panic serving a client: broken handler"), "expected the panic to be logged, got %s", logged)
	addr := receive(t, clientAddr)
	testhelpers.Assert(t, !strings.Contains(logged, addr), "expected the log not to contain %q, got %s", addr, logged)
}

type passthroughMiddlewares struct{}

func (passthroughMiddlewares) AuthenticateMiddleware() func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc { return next }
}

func (passthroughMiddlewares) AuthenticatedMiddleware() func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc { return next }
}

// labelingRoutes has a route whose handler adds a label to the metrics of the request.
type labelingRoutes struct{}

func (labelingRoutes) RegisterRoutes() []web.Route {
	return []web.Route{{Path: "GET /parties/{id}", Handler: func(_ http.ResponseWriter, r *http.Request) {
		_, span, labeler := metrics.SpanFromContext(r.Context(), "handler")
		defer span.End()
		labeler.Add(metrics.ErrorOccurredAttribute())
	}}}
}

// TestNewHTTPServer_RecordsRequestsOnce is not parallel, because it sets the global meter provider like the app does.
func TestNewHTTPServer_RecordsRequestsOnce(t *testing.T) {
	tests := map[string]struct {
		method      string
		path        string
		wantStatus  int
		wantName    string
		wantRoute   string
		wantLabeled bool
	}{
		"route":                 {http.MethodGet, "/parties/42", http.StatusOK, "GET /parties/{id}", "/parties/{id}", true},
		"asset":                 {http.MethodGet, "/dist/app.js", http.StatusOK, "GET /dist/", "/dist/", false},
		"no route":              {http.MethodGet, "/unknown/42", http.StatusNotFound, "GET", "", false},
		"rejected cross-origin": {http.MethodPost, "/parties/42", http.StatusForbidden, "POST", "", false},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			exporter := tracetest.NewInMemoryExporter()
			reader := sdkmetric.NewManualReader()
			telemetry := newStubTelemetry(sdktrace.WithSyncer(exporter))
			telemetry.meterProvider = sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			previous := otel.GetMeterProvider()
			otel.SetMeterProvider(telemetry.meterProvider)
			t.Cleanup(func() { otel.SetMeterProvider(previous) })

			logger := slog.New(slog.DiscardHandler)
			assets := fstest.MapFS{"app.js": {Data: []byte("app()")}}
			server := newHTTPServer("", web.Routes(logger, assets, passthroughMiddlewares{}, labelingRoutes{}), logger, telemetry)

			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("Origin", "https://other.example")
			req.Header.Set("Accept-Encoding", "gzip")
			rec := httptest.NewRecorder()
			server.Handler.ServeHTTP(rec, req)
			testhelpers.Equals(t, tc.wantStatus, rec.Code)

			var serverSpans tracetest.SpanStubs
			for _, span := range exporter.GetSpans() {
				if span.SpanKind == trace.SpanKindServer {
					serverSpans = append(serverSpans, span)
				}
			}
			testhelpers.Equals(t, 1, len(serverSpans))
			testhelpers.Equals(t, tc.wantName, serverSpans[0].Name)
			spanAttributes := attribute.NewSet(serverSpans[0].Attributes...)
			spanRoute, _ := spanAttributes.Value("http.route")
			testhelpers.Equals(t, tc.wantRoute, spanRoute.AsString())

			points := requestDurations(t, reader)
			testhelpers.Equals(t, 1, len(points))
			testhelpers.Equals(t, uint64(1), points[0].Count)
			metricRoute, _ := points[0].Attributes.Value("http.route")
			testhelpers.Equals(t, tc.wantRoute, metricRoute.AsString())
			testhelpers.Equals(t, tc.wantLabeled, points[0].Attributes.HasValue("error"))
		})
	}
}

// requestDurations returns the data points of http.server.request.duration.
func requestDurations(t *testing.T, reader sdkmetric.Reader) []metricdata.HistogramDataPoint[float64] {
	t.Helper()

	var collected metricdata.ResourceMetrics
	testhelpers.Ok(t, reader.Collect(t.Context(), &collected), "failed to collect metrics")

	var points []metricdata.HistogramDataPoint[float64]
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if histogram, ok := m.Data.(metricdata.Histogram[float64]); ok && m.Name == "http.server.request.duration" {
				points = append(points, histogram.DataPoints...)
			}
		}
	}
	return points
}

// stubTelemetry has only the methods that newHTTPServer uses.
type stubTelemetry struct {
	metrics.TelemetryProvider
	meterProvider  metric.MeterProvider
	tracerProvider *sdktrace.TracerProvider
}

func newStubTelemetry(opts ...sdktrace.TracerProviderOption) stubTelemetry {
	return stubTelemetry{meterProvider: noop.NewMeterProvider(), tracerProvider: sdktrace.NewTracerProvider(opts...)}
}

func (s stubTelemetry) MeterProvider() metric.MeterProvider { return s.meterProvider }

func (s stubTelemetry) TracerProvider() *sdktrace.TracerProvider { return s.tracerProvider }

func TestPortInUse(t *testing.T) {
	t.Parallel()

	const schema = "main_port_in_use"

	connPool := testhelpers.SetupConnPool(t.Context(), t, schema)
	config := connPool.Config().ConnConfig
	creds := createMigrationRole(t.Context(), t, connPool, schema)
	collector, collectorEndpoint := startLogCollector(t)
	proxy, certFile := startFakeTMDB(t)
	addr := listen(t).Addr().String()

	stdout, _ := runMain(t,
		"ADDR="+addr,
		"COLLECTOR_ENDPOINT="+collectorEndpoint,
		"HTTPS_PROXY="+proxy,
		"SSL_CERT_FILE="+certFile,
		"DB_MIGRATION_USER="+creds.Username,
		"DB_MIGRATION_PASSWORD="+creds.Password,
		"DB_USERNAME="+creds.Username,
		"DB_PASSWORD="+creds.Password,
		"DB_HOST="+net.JoinHostPort(config.Host, strconv.Itoa(int(config.Port))),
		"DB_DATABASE_NAME="+config.Database,
		"TMDB_API_KEY=key",
	)

	wantError := "listen tcp " + addr + ": bind: " + syscall.EADDRINUSE.Error()
	assertLoggedOnce(t, stdout, wantError)
	assertCollectedOnce(t, collector, wantError)
}

// startFakeTMDB starts a server that answers as TMDB, and returns the URL of a proxy that sends every connection to it,
// whatever host is asked for. The app trusts it when SSL_CERT_FILE is set to the returned file.
func startFakeTMDB(t *testing.T) (string, string) {
	t.Helper()

	const host = "api.themoviedb.org"

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	testhelpers.Ok(t, err, "failed to generate key")
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		DNSNames:              []string{host},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	cert, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	testhelpers.Ok(t, err, "failed to create certificate")
	certFile := filepath.Join(t.TempDir(), "cert.pem")
	err = os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}), 0o600)
	testhelpers.Ok(t, err, "failed to write certificate")

	tmdb := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"genres":[{"id":28,"name":"Action"}]}`)
	}))
	tmdb.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{cert}, PrivateKey: key}}}
	tmdb.StartTLS()
	t.Cleanup(tmdb.Close)

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "only CONNECT is supported", http.StatusMethodNotAllowed)
			return
		}

		upstream, err := net.Dial("tcp", tmdb.Listener.Addr().String())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer func() { _ = upstream.Close() }()

		client, buffered, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = client.Close() }()
		_, _ = io.WriteString(client, "HTTP/1.1 200 OK\r\n\r\n")

		go func() {
			_, _ = io.Copy(upstream, buffered)
			_ = upstream.Close()
		}()
		_, _ = io.Copy(client, upstream)
	}))
	t.Cleanup(proxy.Close)

	return proxy.URL, certFile
}

func TestFinishesWithin(t *testing.T) {
	t.Parallel()

	if !finishesWithin(20*time.Second, func() {}) {
		t.Fatal("expected a function that returns to finish")
	}

	block := make(chan struct{})
	defer close(block)
	if finishesWithin(time.Millisecond, func() { <-block }) {
		t.Fatal("expected a function that blocks not to finish")
	}
}

func TestShutdownFitsInDockerStopPeriod(t *testing.T) {
	t.Parallel()

	const dockerStopPeriod = 10 * time.Second
	if total := serverShutdownTimeout + poolCloseTimeout + telemetryShutdownTimeout; total >= dockerStopPeriod {
		t.Fatalf("expected shutdown to take less than %s, but it can take %s", dockerStopPeriod, total)
	}
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()

	var v T
	select {
	case v = <-ch:
	case <-time.After(20 * time.Second):
		t.Fatal("timed out waiting")
	}

	return v
}

// startMainWaitingForTMDB starts main in a subprocess and returns once it is waiting for a response from TMDB.
func startMainWaitingForTMDB(t *testing.T, collectorEndpoint string) (*exec.Cmd, io.Reader) {
	t.Helper()

	// The app connects to TMDB through this proxy, which never answers.
	proxy := listen(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	cmd := exec.CommandContext(ctx, os.Args[0])
	cmd.Env = []string{
		runMainEnv + "=1",
		"COLLECTOR_ENDPOINT=" + collectorEndpoint,
		"HTTPS_PROXY=http://" + proxy.Addr().String(),
		"DB_MIGRATION_USER=migrator",
		"DB_MIGRATION_PASSWORD=password",
		"DB_USERNAME=app",
		"DB_PASSWORD=password",
		"DB_HOST=127.0.0.1:1",
		"DB_DATABASE_NAME=movieswithfriends",
		"TMDB_API_KEY=key",
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("failed to create pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
	})

	if err := proxy.(*net.TCPListener).SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		t.Fatalf("failed to set deadline: %v", err)
	}
	conn, err := proxy.Accept()
	if err != nil {
		t.Fatalf("expected a connection to TMDB, got %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return cmd, stdout
}

// runMain runs main in a subprocess with only the given environment, and requires it to exit with code 1.
func runMain(t *testing.T, env ...string) (string, time.Duration) {
	t.Helper()

	stdout, _, elapsed := runMainExpectingExit(t, 1, env...)

	return stdout, elapsed
}

func runMainExpectingExit(t *testing.T, wantCode int, env ...string) (string, string, time.Duration) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, os.Args[0])
	cmd.Env = append([]string{runMainEnv + "=1"}, env...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	err := cmd.Run()
	elapsed := time.Since(start)

	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != wantCode {
		t.Fatalf("expected exit code %d, got %v\nstdout: %s\nstderr: %s", wantCode, err, stdout.String(), stderr.String())
	}

	return stdout.String(), stderr.String(), elapsed
}

func assertLoggedOnce(t *testing.T, stdout, msg string) {
	t.Helper()

	if got := strings.Count(stdout, `"msg":"`+msg+`"`); got != 1 {
		t.Fatalf("expected %q to be logged once, got %d times in:\n%s", msg, got, stdout)
	}
}

func assertCollectedOnce(t *testing.T, collector *logCollector, msg string) {
	t.Helper()

	count := 0
	for _, body := range collector.logBodies() {
		if body == msg {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected the collector to receive %q once, got logs %q", msg, collector.logBodies())
	}
}

type logCollector struct {
	collogspb.UnimplementedLogsServiceServer

	mu      sync.Mutex
	records []*logspb.LogRecord
}

func (c *logCollector) Export(_ context.Context, req *collogspb.ExportLogsServiceRequest) (*collogspb.ExportLogsServiceResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	for _, resource := range req.GetResourceLogs() {
		for _, scope := range resource.GetScopeLogs() {
			c.records = append(c.records, scope.GetLogRecords()...)
		}
	}

	return &collogspb.ExportLogsServiceResponse{}, nil
}

func (c *logCollector) logRecords() []*logspb.LogRecord {
	c.mu.Lock()
	defer c.mu.Unlock()

	return slices.Clone(c.records)
}

func (c *logCollector) logBodies() []string {
	var bodies []string
	for _, record := range c.logRecords() {
		bodies = append(bodies, record.GetBody().GetStringValue())
	}

	return bodies
}

func startLogCollector(t *testing.T) (*logCollector, string) {
	t.Helper()

	listener := listen(t)
	collector := &logCollector{}
	server := grpc.NewServer()
	collogspb.RegisterLogsServiceServer(server, collector)

	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	return collector, listener.Addr().String()
}

func listen(t *testing.T) net.Listener {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	return listener
}

// assertNoConnection must be called once the client has exited. The kernel queues connections until they are
// accepted, so any that were made are still found.
func assertNoConnection(t *testing.T, listener net.Listener) {
	t.Helper()

	if err := listener.(*net.TCPListener).SetDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatalf("failed to set deadline: %v", err)
	}

	conn, err := listener.Accept()
	if err == nil {
		_ = conn.Close()
		t.Fatal("expected no database connection, but one was made")
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("failed to check for connections: %v", err)
	}
}
