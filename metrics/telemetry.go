package metrics

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"

	slogmulti "github.com/samber/slog-multi"
	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	otelmetric "go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/trace"
	oteltrace "go.opentelemetry.io/otel/trace"
)

// Metric represents a metric that can be collected by the server.
type Metric struct {
	Name        string
	Unit        string
	Description string
}

// Config holds the configuration for the telemetry.
type Config struct {
	ServiceName       string
	ServiceVersion    string
	Enabled           bool
	CollectorEndpoint string
	LogLevel          slog.Level
}

type TelemetryProvider interface {
	IncreaseUserRegisteredCounter(context.Context, *slog.Logger)
	IncreseInvitationAcceptedCounter(context.Context, *slog.Logger)
	IncreaseInvitationDeclinedCounter(context.Context, *slog.Logger)
	MeterInt64Counter(metric Metric) (otelmetric.Int64Counter, error)
	Shutdown(ctx context.Context) error
	MeterProvider() otelmetric.MeterProvider
	TracerProvider() *trace.TracerProvider
	Logger() *slog.Logger
}

// telemetry is a wrapper around the OpenTelemetry logger, meter, and tracer.
type telemetry struct {
	lp             *log.LoggerProvider
	meterProvider  *metric.MeterProvider
	tracerProvider *trace.TracerProvider
	logger         *slog.Logger
	meter          otelmetric.Meter
	tracer         oteltrace.Tracer
	cfg            Config
}

// NewTelemetry creates a new telemetry instance.
func NewTelemetry(ctx context.Context, cfg Config) (TelemetryProvider, error) {
	rp := newResource(cfg.ServiceName, cfg.ServiceVersion)

	lp, err := newLoggerProvider(ctx, rp, cfg.CollectorEndpoint)
	if err != nil {
		return nil, fmt.Errorf("failed to create logger: %w", err)
	}

	logger := newLogger(os.Stdout, lp, cfg.LogLevel)

	mp, err := newMeterProvider(ctx, rp, cfg.CollectorEndpoint)
	if err != nil {
		return nil, fmt.Errorf("failed to create meter: %w", err)
	}
	meter := mp.Meter(cfg.ServiceName)

	tp, err := newTracerProvider(ctx, rp, cfg.CollectorEndpoint)
	if err != nil {
		return nil, fmt.Errorf("failed to create tracer: %w", err)
	}
	tracer := tp.Tracer(cfg.ServiceName)

	return &telemetry{
		lp:             lp,
		meterProvider:  mp,
		tracerProvider: tp,
		logger:         logger,
		meter:          meter,
		tracer:         tracer,
		cfg:            cfg,
	}, nil
}

// newLogger creates a logger that writes records at or above level to both w and lp.
func newLogger(w io.Writer, lp *log.LoggerProvider, level slog.Level) *slog.Logger {
	// The otelslog handler has no level option of its own.
	withMinLevel := slogmulti.NewEnabledInlineMiddleware(
		func(ctx context.Context, l slog.Level, next func(context.Context, slog.Level) bool) bool {
			return l >= level && next(ctx, l)
		},
	)

	return slog.New(
		slogmulti.Fanout(
			slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level}),
			withMinLevel(otelslog.NewHandler("movieswithfriends", otelslog.WithLoggerProvider(lp), otelslog.WithSource(true))),
		))
}

// MeterInt64UpDownCounter creates a new int64 up down counter metric.
func (t *telemetry) MeterInt64Counter(metric Metric) (otelmetric.Int64Counter, error) { //nolint:ireturn
	counter, err := t.meter.Int64Counter(
		metric.Name,
		otelmetric.WithDescription(metric.Description),
		otelmetric.WithUnit(metric.Unit),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create counter: %w", err)
	}

	return counter, nil
}

func (t *telemetry) Logger() *slog.Logger {
	return t.logger
}

func (t *telemetry) MeterProvider() otelmetric.MeterProvider {
	return t.meterProvider
}

func (t *telemetry) TracerProvider() *trace.TracerProvider {
	return t.tracerProvider
}

// Shutdown flushes and shuts down the logger, meter, and tracer. It returns once ctx is done, even if they are not.
func (t *telemetry) Shutdown(ctx context.Context) error {
	return shutdownAll(ctx,
		component{name: "logger", shutdown: t.lp.Shutdown},
		component{name: "meter", shutdown: t.meterProvider.Shutdown},
		component{name: "tracer", shutdown: t.tracerProvider.Shutdown},
	)
}

type component struct {
	name     string
	shutdown func(context.Context) error
}

// shutdownAll shuts the components down concurrently, so that a slow one does not use up the time of the others.
func shutdownAll(ctx context.Context, components ...component) error {
	results := make([]chan error, len(components))
	for i, c := range components {
		results[i] = make(chan error, 1)
		go func() { results[i] <- c.shutdown(ctx) }()
	}

	errs := make([]error, 0, len(components))
	for i, c := range components {
		if err := waitForResult(ctx, results[i]); err != nil {
			errs = append(errs, fmt.Errorf("failed to shut down %s: %w", c.name, err))
		}
	}

	return errors.Join(errs...)
}

// waitForResult stops waiting when ctx is done, so a shutdown that ignores its deadline cannot block the caller.
func waitForResult(ctx context.Context, result <-chan error) error {
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
	}

	// Both can be ready at once, and a finished shutdown must not be reported as timed out.
	select {
	case err := <-result:
		return err
	default:
		return ctx.Err()
	}
}

func SpanFromContext(ctx context.Context, spanName string) (context.Context, oteltrace.Span, *otelhttp.Labeler) {
	ctx, span := oteltrace.SpanFromContext(ctx).TracerProvider().Tracer("metrics").Start(ctx, spanName)
	labeler, _ := otelhttp.LabelerFromContext(ctx)
	return ctx, span, labeler
}

func ErrorOccurredAttribute() attribute.KeyValue {
	return attribute.Bool("error", true)
}

func ErrorTypeAttribute(errType string) attribute.KeyValue {
	return attribute.String("errorType", errType)
}
