// Package trace gives every request a trace ID and logs it, in the format Cloud Logging
// links to Cloud Trace. It keeps the ID the gateway sent, so one search finds the request
// in every service.
package trace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"
)

type ctxKey struct{}

// Setup makes slog write JSON lines that Cloud Logging reads, with the trace ID on every
// line logged with a request's context.
func Setup(project string) {
	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 {
			switch a.Key {
			case slog.MessageKey:
				a.Key = "message"
			case slog.LevelKey:
				a.Key = "severity"
				if a.Value.Any() == slog.LevelWarn {
					a.Value = slog.StringValue("WARNING")
				}
			}
		}
		return a
	}})
	slog.SetDefault(slog.New(handler{h, project}))
}

type handler struct {
	slog.Handler
	project string
}

func (h handler) Handle(ctx context.Context, r slog.Record) error {
	if id, ok := ctx.Value(ctxKey{}).(string); ok {
		if h.project != "" {
			r.AddAttrs(slog.String("logging.googleapis.com/trace", "projects/"+h.project+"/traces/"+id))
		}
		r.AddAttrs(slog.String("traceId", id))
	}
	return h.Handler.Handle(ctx, r)
}

func (h handler) WithAttrs(as []slog.Attr) slog.Handler {
	return handler{h.Handler.WithAttrs(as), h.project}
}
func (h handler) WithGroup(n string) slog.Handler { return handler{h.Handler.WithGroup(n), h.project} }

// ID returns the trace ID from the "traceparent" or X-Cloud-Trace-Context header, or a new one.
func ID(r *http.Request) string {
	if p := strings.Split(r.Header.Get("traceparent"), "-"); len(p) == 4 && len(p[1]) == 32 {
		return p[1]
	}
	if id, _, _ := strings.Cut(r.Header.Get("X-Cloud-Trace-Context"), "/"); len(id) == 32 {
		return id
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Middleware puts the trace ID in the request context and the X-Trace-Id response header,
// and logs one line per request.
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := ID(r)
		ctx := context.WithValue(r.Context(), ctxKey{}, id)
		w.Header().Set("X-Trace-Id", id)
		rec := &status{ResponseWriter: w, code: http.StatusOK}
		start := time.Now()
		next.ServeHTTP(rec, r.WithContext(ctx))
		slog.InfoContext(ctx, "request", "method", r.Method, "path", r.URL.Path,
			"status", rec.code, "ms", time.Since(start).Milliseconds())
	})
}

type status struct {
	http.ResponseWriter
	code int
}

func (s *status) WriteHeader(code int) { s.code = code; s.ResponseWriter.WriteHeader(code) }
