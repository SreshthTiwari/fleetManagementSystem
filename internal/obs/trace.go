package obs

import (
	"context"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// InitTracing installs an OTLP/HTTP trace exporter when
// OTEL_EXPORTER_OTLP_ENDPOINT is set; otherwise tracing stays a no-op and
// costs nothing. The returned function flushes spans on shutdown.
func InitTracing(ctx context.Context, service string) func() {
	otel.SetTextMapPropagator(propagation.TraceContext{})
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" {
		return func() {}
	}
	exp, err := otlptracehttp.New(ctx) // honours the standard OTEL_* env vars
	if err != nil {
		log.Printf("tracing disabled: %v", err)
		return func() {}
	}
	res, _ := resource.New(ctx, resource.WithAttributes(attribute.String("service.name", service)))
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exp), sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(traceRatio())))) // default 1%: the hot path is 50k events/s
	otel.SetTracerProvider(tp)
	log.Printf("tracing: exporting spans for %s to %s", service, os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"))
	return func() {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = tp.Shutdown(c)
	}
}

// Tracer returns the named tracer (no-op until InitTracing succeeds).
func Tracer(name string) trace.Tracer { return otel.Tracer(name) }

type headerCarrier struct{ r *kgo.Record }

func (c headerCarrier) Get(key string) string {
	for _, h := range c.r.Headers {
		if h.Key == key {
			return string(h.Value)
		}
	}
	return ""
}
func (c headerCarrier) Set(key, val string) {
	for i, h := range c.r.Headers {
		if h.Key == key {
			c.r.Headers[i].Value = []byte(val)
			return
		}
	}
	c.r.Headers = append(c.r.Headers, kgo.RecordHeader{Key: key, Value: []byte(val)})
}
func (c headerCarrier) Keys() []string {
	ks := make([]string, 0, len(c.r.Headers))
	for _, h := range c.r.Headers {
		ks = append(ks, h.Key)
	}
	return ks
}

// InjectTrace writes the W3C traceparent of ctx into the record's headers.
func InjectTrace(ctx context.Context, r *kgo.Record) {
	otel.GetTextMapPropagator().Inject(ctx, headerCarrier{r})
}

// ExtractTrace returns ctx carrying the trace context found in the record's headers.
func ExtractTrace(ctx context.Context, r *kgo.Record) context.Context {
	return otel.GetTextMapPropagator().Extract(ctx, headerCarrier{r})
}

// traceRatio is the head-sampling fraction, FLEET_TRACE_RATIO (default 0.01).
func traceRatio() float64 {
	if v, err := strconv.ParseFloat(os.Getenv("FLEET_TRACE_RATIO"), 64); err == nil && v >= 0 && v <= 1 {
		return v
	}
	return 0.01
}
