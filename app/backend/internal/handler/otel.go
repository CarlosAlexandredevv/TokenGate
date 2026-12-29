package handler

import (
	"net/http"

	"github.com/CarlosAlexandredevv/TokenGate/internal/observability"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (sr *statusRecorder) WriteHeader(code int) {
	if !sr.wroteHeader {
		sr.status = code
		sr.wroteHeader = true
	}
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Write(b []byte) (int, error) {
	if !sr.wroteHeader {
		sr.status = http.StatusOK
		sr.wroteHeader = true
	}
	return sr.ResponseWriter.Write(b)
}

// Unwrap preserves http.ResponseController access to Flush and SetWriteDeadline for SSE streaming.
func (sr *statusRecorder) Unwrap() http.ResponseWriter {
	return sr.ResponseWriter
}

func withHTTPTracing(obs *observability.Provider, route string, next http.HandlerFunc) http.HandlerFunc {
	if obs == nil {
		obs = observability.Noop()
	}
	return func(w http.ResponseWriter, r *http.Request) {
		reqID := resolveRequestID(r.Header.Get("X-Request-Id"))
		w.Header().Set("X-Request-Id", reqID)

		extractedCtx := obs.Propagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		spanCtx, span := obs.Tracer().Start(extractedCtx, r.Method+" "+route,
			trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(
				attribute.String("http.request.method", r.Method),
				attribute.String("http.route", route),
				attribute.String("request.id", reqID),
			),
		)
		defer span.End()

		rec := &statusRecorder{ResponseWriter: w}
		next(rec, r.WithContext(spanCtx))

		if rec.wroteHeader {
			span.SetAttributes(attribute.Int("http.response.status_code", rec.status))
			if rec.status >= 500 {
				span.SetStatus(codes.Error, http.StatusText(rec.status))
			} else {
				span.SetStatus(codes.Ok, "")
			}
		} else {
			span.SetAttributes(attribute.Int("http.response.status_code", 0))
			if spanCtx.Err() != nil {
				span.SetStatus(codes.Error, spanCtx.Err().Error())
			}
		}
	}
}
