package metrics

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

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
