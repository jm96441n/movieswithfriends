package metrics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/log"
)

// recordingExporter keeps the bodies of the records it is given. It is not safe for concurrent use.
type recordingExporter struct {
	bodies []string
}

func (e *recordingExporter) Export(_ context.Context, records []log.Record) error {
	for _, r := range records {
		e.bodies = append(e.bodies, r.Body().AsString())
	}
	return nil
}

func (e *recordingExporter) Shutdown(context.Context) error   { return nil }
func (e *recordingExporter) ForceFlush(context.Context) error { return nil }

func TestNewLoggerAppliesLevelToEveryOutput(t *testing.T) {
	t.Parallel()

	levels := []slog.Level{slog.LevelDebug, slog.LevelInfo, slog.LevelWarn, slog.LevelError}

	tests := map[string]struct {
		level slog.Level
		want  []string
	}{
		"debug": {slog.LevelDebug, []string{"DEBUG", "INFO", "WARN", "ERROR"}},
		"info":  {slog.LevelInfo, []string{"INFO", "WARN", "ERROR"}},
		"error": {slog.LevelError, []string{"ERROR"}},
	}

	derive := map[string]func(*slog.Logger) *slog.Logger{
		"plain":      func(l *slog.Logger) *slog.Logger { return l },
		"with attrs": func(l *slog.Logger) *slog.Logger { return l.With("key", "value") },
		"with group": func(l *slog.Logger) *slog.Logger { return l.WithGroup("group") },
	}

	for name, test := range tests {
		for deriveName, deriveLogger := range derive {
			t.Run(name+" "+deriveName, func(t *testing.T) {
				t.Parallel()

				var stdout bytes.Buffer
				exporter := &recordingExporter{}
				lp := log.NewLoggerProvider(log.WithProcessor(log.NewSimpleProcessor(exporter)))
				logger := deriveLogger(newLogger(&stdout, lp, test.level))

				for _, level := range levels {
					if got, want := logger.Enabled(t.Context(), level), level >= test.level; got != want {
						t.Errorf("expected Enabled(%s) to be %t, got %t", level, want, got)
					}
					logger.Log(t.Context(), level, level.String())
				}

				var written []string
				for line := range strings.Lines(stdout.String()) {
					var record struct{ Msg string }
					if err := json.Unmarshal([]byte(line), &record); err != nil {
						t.Fatalf("failed to parse log line %q: %v", line, err)
					}
					written = append(written, record.Msg)
				}

				if !slices.Equal(written, test.want) {
					t.Errorf("expected %v on stdout, got %v", test.want, written)
				}
				if !slices.Equal(exporter.bodies, test.want) {
					t.Errorf("expected %v to be exported, got %v", test.want, exporter.bodies)
				}
			})
		}
	}
}

func TestShutdownAll(t *testing.T) {
	t.Parallel()

	succeed := func(context.Context) error { return nil }

	tests := map[string]func(t *testing.T){
		"returns nil when every component shuts down": func(t *testing.T) {
			err := shutdownAll(t.Context(), component{"logger", succeed}, component{"meter", succeed})
			if err != nil {
				t.Fatalf("expected no error, got %v", err)
			}
		},
		"reports every failure by component name": func(t *testing.T) {
			errLogger, errTracer := errors.New("logger broke"), errors.New("tracer broke")

			err := shutdownAll(t.Context(),
				component{"logger", func(context.Context) error { return errLogger }},
				component{"meter", succeed},
				component{"tracer", func(context.Context) error { return errTracer }},
			)
			if !errors.Is(err, errLogger) || !errors.Is(err, errTracer) {
				t.Fatalf("expected both failures, got %v", err)
			}
			if !strings.Contains(err.Error(), "failed to shut down logger") || strings.Contains(err.Error(), "meter") {
				t.Fatalf("expected only the failed components to be named, got %v", err)
			}
		},
		"a component that ignores its deadline neither blocks nor starves the others": func(t *testing.T) {
			release := make(chan struct{})
			defer close(release)

			ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
			defer cancel()

			meterCtxErr := make(chan error, 1)
			returned := make(chan error, 1)
			go func() {
				returned <- shutdownAll(ctx,
					component{"logger", func(context.Context) error { <-release; return nil }},
					component{"meter", func(ctx context.Context) error { meterCtxErr <- ctx.Err(); return nil }},
				)
			}()

			select {
			case err := <-returned:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("expected a deadline error, got %v", err)
				}
				if strings.Contains(err.Error(), "meter") {
					t.Fatalf("expected the meter shutdown to succeed, got %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("shutdownAll did not return after its deadline")
			}

			if err := <-meterCtxErr; err != nil {
				t.Fatalf("expected the meter to start with time left, got %v", err)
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
