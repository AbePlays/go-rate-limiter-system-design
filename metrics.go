package main

import (
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
)

// metrics counts decisions made by the rate-limit middleware on real routes.
// The demo UI's simulated calls bypass the middleware and are not counted.
type metrics struct {
	rateLimited     atomic.Int64
	fallbackAllowed atomic.Int64
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusRecorder) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}

func (m *metrics) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.Header().Get("X-RateLimit-Fallback") == "true" {
			m.fallbackAllowed.Add(1)
			slog.Warn("rate limiter fail-open fallback",
				"method", r.Method, "path", r.URL.Path, "status", rec.status)
		}
		if rec.status == http.StatusTooManyRequests {
			m.rateLimited.Add(1)
		}
	})
}

func (m *metrics) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	fmt.Fprintf(w, "# HELP rate_limited_total Total requests rejected with 429 by the rate-limit middleware.\n")
	fmt.Fprintf(w, "# TYPE rate_limited_total counter\n")
	fmt.Fprintf(w, "rate_limited_total %d\n", m.rateLimited.Load())
	fmt.Fprintf(w, "# HELP fallback_allow_total Total requests admitted by fail-open fallback.\n")
	fmt.Fprintf(w, "# TYPE fallback_allow_total counter\n")
	fmt.Fprintf(w, "fallback_allow_total %d\n", m.fallbackAllowed.Load())
}
