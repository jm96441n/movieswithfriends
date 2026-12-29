package metrics

import (
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"
)

// Not parallel, because it sets environment variables.
func TestTracerProviderCapsAttributeValues(t *testing.T) {
	const (
		spanLimitEnv    = "OTEL_SPAN_ATTRIBUTE_VALUE_LENGTH_LIMIT"
		generalLimitEnv = "OTEL_ATTRIBUTE_VALUE_LENGTH_LIMIT"
	)

	tests := map[string]struct {
		env    map[string]string
		length int
		want   int
	}{
		"keeps a value at the cap":            {length: maxSpanAttributeLength, want: maxSpanAttributeLength},
		"cuts a longer value":                 {length: 1 << 20, want: maxSpanAttributeLength},
		"uses the limit for spans":            {env: map[string]string{spanLimitEnv: "10", generalLimitEnv: "20"}, length: 100, want: 10},
		"uses the limit for all attributes":   {env: map[string]string{generalLimitEnv: "20"}, length: 100, want: 20},
		"allows a limit above the cap":        {env: map[string]string{spanLimitEnv: "5000"}, length: 6000, want: 5000},
		"caps when the variable is unlimited": {env: map[string]string{spanLimitEnv: "-1"}, length: 1 << 20, want: maxSpanAttributeLength},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			// The SDK treats an empty variable as unset.
			t.Setenv(spanLimitEnv, test.env[spanLimitEnv])
			t.Setenv(generalLimitEnv, test.env[generalLimitEnv])

			exporter := tracetest.NewInMemoryExporter()
			tp := trace.NewTracerProvider(tracerProviderOptions(newResource("test", "1"), trace.WithSyncer(exporter))...)

			// otelhttp sets attributes at the start of a span and later.
			value := strings.Repeat("a", test.length)
			_, span := tp.Tracer("test").Start(t.Context(), "request", oteltrace.WithAttributes(attribute.String("start", value)))
			span.SetAttributes(attribute.String("later", value))
			span.End()

			spans := exporter.GetSpans()
			if len(spans) != 1 || len(spans[0].Attributes) != 2 {
				t.Fatalf("expected one span with two attributes, got %d spans", len(spans))
			}
			for _, attr := range spans[0].Attributes {
				if got := len(attr.Value.AsString()); got != test.want {
					t.Errorf("expected attribute %q to have length %d, got %d", attr.Key, test.want, got)
				}
			}
		})
	}
}
