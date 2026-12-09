package esdm

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// ExportInterval is how often the metrics leave (nimbus's periodic reader).
const ExportInterval = 10 * time.Second

// telemetryScope names the instruments; it is not part of the family contract.
const telemetryScope = "esdm2golang"

// Telemetry is the exporters of one process: the spans `HTTP <method> <path>`, `router.route` and
// `<store>.writeEvents` and their metrics. Without it every span and instrument here is a no-op.
type Telemetry struct {
	traces  *sdktrace.TracerProvider
	metrics *sdkmetric.MeterProvider
}

type instruments struct {
	tracer     trace.Tracer
	routed     metric.Int64Counter
	routing    metric.Float64Histogram
	operations metric.Int64Counter
	duration   metric.Float64Histogram
	eventSize  metric.Int64Histogram
}

var telemetryNow atomic.Pointer[instruments]

// TelemetryFromEnv registers the exporters when OTEL_EXPORTER_OTLP_ENDPOINT is set; telemetry never takes the app down.
func TelemetryFromEnv(appName string) *Telemetry {
	endpoint := strings.TrimRight(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"), "/")
	if endpoint == "" {
		return nil
	}
	service, ok := os.LookupEnv("OTEL_SERVICE_NAME")
	if !ok {
		service = appName
	}
	t, err := StartTelemetry(endpoint, service)
	if err != nil {
		slog.Error("OpenTelemetry setup failed (continuing without): " + err.Error())
		return nil
	}
	slog.Info("OpenTelemetry SDK registered, exporting to " + endpoint)
	return t
}

// StartTelemetry exports over OTLP/HTTP to endpoint/v1/traces and endpoint/v1/metrics.
func StartTelemetry(endpoint, service string) (*Telemetry, error) {
	ctx := context.Background()
	described, err := resource.Merge(resource.Default(), resource.NewSchemaless(attribute.String("service.name", service)))
	if err != nil {
		return nil, err
	}
	spans, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(endpoint+"/v1/traces"))
	if err != nil {
		return nil, err
	}
	measures, err := otlpmetrichttp.New(ctx, otlpmetrichttp.WithEndpointURL(endpoint+"/v1/metrics"))
	if err != nil {
		return nil, err
	}
	traces := sdktrace.NewTracerProvider(sdktrace.WithBatcher(spans), sdktrace.WithResource(described))
	reader := sdkmetric.NewPeriodicReader(measures, sdkmetric.WithInterval(ExportInterval))
	metrics := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader), sdkmetric.WithResource(described))
	return TelemetryOf(traces, metrics), nil
}

// TelemetryOf hands the app's spans and metrics to these providers.
func TelemetryOf(traces *sdktrace.TracerProvider, metrics *sdkmetric.MeterProvider) *Telemetry {
	meter := metrics.Meter(telemetryScope)
	in := &instruments{tracer: traces.Tracer(telemetryScope)}
	in.routed, _ = meter.Int64Counter("router_messages_routed_total", metric.WithDescription("Total number of messages routed"))
	in.routing, _ = meter.Float64Histogram("router_routing_duration_seconds",
		metric.WithDescription("Duration of message routing in seconds"), metric.WithUnit("s"))
	in.operations, _ = meter.Int64Counter(storeSystem+"_operation_total", metric.WithDescription("Total number of event store operations"))
	in.duration, _ = meter.Float64Histogram(storeSystem+"_operation_duration_seconds",
		metric.WithDescription("Duration of event store operations in seconds"), metric.WithUnit("s"))
	in.eventSize, _ = meter.Int64Histogram(storeSystem+"_event_size_bytes",
		metric.WithDescription("Size of events written to the event store in bytes"), metric.WithUnit("By"))
	telemetryNow.Store(in)
	return &Telemetry{traces: traces, metrics: metrics}
}

// Shutdown flushes what is still buffered and stops both exporters.
func (t *Telemetry) Shutdown() {
	if t == nil {
		return
	}
	telemetryNow.Store(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = t.traces.Shutdown(ctx)
	_ = t.metrics.Shutdown(ctx)
}

func outcome(ok bool) string {
	if ok {
		return "success"
	}
	return "error"
}

// Routed is `router.route`: one command or query, named by its message type, timed and counted like nimbus's router.
func Routed[T any](ctx context.Context, router, messageType, correlationID string, run func(context.Context) (T, *APIError)) (T, *APIError) {
	in := telemetryNow.Load()
	if in == nil {
		return run(ctx)
	}
	if messageType == "" {
		messageType = "unknown"
	}
	attributes := []attribute.KeyValue{
		attribute.String("messaging.system", "nimbusRouter"),
		attribute.String("messaging.router_name", router),
		attribute.String("messaging.operation", "route"),
		attribute.String("messaging.destination", messageType),
	}
	if correlationID != "" {
		attributes = append(attributes, attribute.String("correlation_id", correlationID))
	}
	ctx, span := in.tracer.Start(ctx, "router.route", trace.WithSpanKind(trace.SpanKindInternal), trace.WithAttributes(attributes...))
	defer span.End()
	began := time.Now()
	answer, refused := run(ctx)
	if refused != nil {
		span.SetStatus(codes.Error, "")
	}
	labels := []attribute.KeyValue{attribute.String("router_name", router), attribute.String("message_type", messageType)}
	in.routed.Add(ctx, 1, metric.WithAttributes(append(labels, attribute.String("status", outcome(refused == nil)))...))
	in.routing.Record(ctx, time.Since(began).Seconds(), metric.WithAttributes(labels...))
	return answer, refused
}

// statusWriter keeps the status of the answer for the span of the request.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// Traced is `HTTP <method> <path>`: the server span of one request, child of the caller's `traceparent`.
func Traced(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		in := telemetryNow.Load()
		if in == nil {
			next.ServeHTTP(w, r)
			return
		}
		ctx := propagation.TraceContext{}.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		// The query string may hold what a person typed, so no attribute has it.
		path := r.URL.Path
		attributes := []attribute.KeyValue{
			attribute.String("http.method", r.Method), attribute.String("url.path", path), attribute.String("http.target", path),
		}
		if id := CorrelationId(r); id != "" {
			attributes = append(attributes, attribute.String("correlation_id", id))
		}
		ctx, span := in.tracer.Start(ctx, "HTTP "+r.Method+" "+path, trace.WithSpanKind(trace.SpanKindServer), trace.WithAttributes(attributes...))
		defer span.End()
		answer := &statusWriter{ResponseWriter: w}
		defer func() {
			if cause := recover(); cause != nil {
				span.SetStatus(codes.Error, "")
				panic(cause)
			}
		}()
		next.ServeHTTP(answer, r.WithContext(ctx))
		if answer.status == 0 {
			answer.status = http.StatusOK
		}
		span.SetAttributes(attribute.Int("http.status_code", answer.status))
		if answer.status >= 400 {
			span.SetStatus(codes.Error, "")
		}
	})
}

// StoreCall is `<store>.<operation>`: one call to the event store as a client span, counted and timed.
func StoreCall(ctx context.Context, operation string, run func(context.Context) error) error {
	in := telemetryNow.Load()
	if in == nil {
		return run(ctx)
	}
	ctx, span := in.tracer.Start(ctx, storeSystem+"."+operation, trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("db.system", storeSystem), attribute.String("db.operation", operation)))
	defer span.End()
	began := time.Now()
	err := run(ctx)
	if err != nil {
		span.SetStatus(codes.Error, "")
	}
	in.operations.Add(ctx, 1, metric.WithAttributes(attribute.String("operation", operation), attribute.String("status", outcome(err == nil))))
	in.duration.Record(ctx, time.Since(began).Seconds(), metric.WithAttributes(attribute.String("operation", operation)))
	return err
}

// EventSize records the size of one event written to the store, as the app serializes it.
func EventSize(ctx context.Context, bytes int) {
	if in := telemetryNow.Load(); in != nil {
		in.eventSize.Record(ctx, int64(bytes))
	}
}
