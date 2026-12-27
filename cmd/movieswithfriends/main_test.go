package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	"google.golang.org/grpc"
)

// runMainEnv makes the test binary behave like the real one, so tests can check its exit code and output.
const runMainEnv = "MOVIESWITHFRIENDS_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) != "" {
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

			count := 0
			for _, body := range collector.logBodies() {
				if body == missingEnvError {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("expected the collector to receive %q once, got logs %q", missingEnvError, collector.logBodies())
			}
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

// runMain runs main in a subprocess with only the given environment, and requires it to exit with code 1.
func runMain(t *testing.T, env ...string) (string, time.Duration) {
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
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		t.Fatalf("expected exit code 1, got %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	}

	return stdout.String(), elapsed
}

func assertLoggedOnce(t *testing.T, stdout, msg string) {
	t.Helper()

	if got := strings.Count(stdout, `"msg":"`+msg+`"`); got != 1 {
		t.Fatalf("expected %q to be logged once, got %d times in:\n%s", msg, got, stdout)
	}
}

type logCollector struct {
	collogspb.UnimplementedLogsServiceServer

	mu     sync.Mutex
	bodies []string
}

func (c *logCollector) Export(_ context.Context, req *collogspb.ExportLogsServiceRequest) (*collogspb.ExportLogsServiceResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	for _, resource := range req.GetResourceLogs() {
		for _, scope := range resource.GetScopeLogs() {
			for _, record := range scope.GetLogRecords() {
				c.bodies = append(c.bodies, record.GetBody().GetStringValue())
			}
		}
	}

	return &collogspb.ExportLogsServiceResponse{}, nil
}

func (c *logCollector) logBodies() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return slices.Clone(c.bodies)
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
