package obs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

func installTestTracing(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(prev) })
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{}, propagation.Baggage{},
	))
	return rec
}

func TestTracingHTTPAndPropagation(t *testing.T) {
	rec := installTestTracing(t)

	var traceparent string
	h := Tracing(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, span := StartClientSpan(r.Context(), "/lumen.v1.SearchService/Search")
		span.End()
		md, ok := metadata.FromOutgoingContext(InjectContext(ctx))
		if !ok {
			t.Error("no outgoing metadata")
		}
		if vals := md.Get("traceparent"); len(vals) > 0 {
			traceparent = vals[0]
		}
		w.WriteHeader(http.StatusOK)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/indexes/x/documents:search", nil))

	if traceparent == "" {
		t.Fatal("trace context was not injected into gRPC metadata")
	}
	spans := rec.Ended()
	if len(spans) != 2 {
		t.Fatalf("want 2 spans (http server + grpc client), got %d", len(spans))
	}
	kinds := map[string]bool{}
	for _, sp := range spans {
		kinds[sp.SpanKind().String()] = true
	}
	if !kinds["server"] || !kinds["client"] {
		t.Fatalf("expected server and client spans, got %v", kinds)
	}
}

func TestTraceUnaryServerExtractsParent(t *testing.T) {
	rec := installTestTracing(t)

	// Build an incoming context carrying a valid traceparent header.
	md := metadata.MD{}
	md.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	ctx := metadata.NewIncomingContext(context.Background(), md)

	interceptor := TraceUnaryServer()
	info := &grpc.UnaryServerInfo{FullMethod: "/lumen.v1.SearchService/Search"}
	_, err := interceptor(ctx, nil, info, func(context.Context, any) (any, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}

	spans := rec.Ended()
	if len(spans) != 1 {
		t.Fatalf("want 1 span, got %d", len(spans))
	}
	if got := spans[0].SpanContext().TraceID().String(); got != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("server span did not inherit remote trace id: %s", got)
	}
}
