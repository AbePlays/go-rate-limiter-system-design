package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/AbePlays/go-rate-limiter-system-design/internal/ui"
	"github.com/AbePlays/go-rate-limiter-system-design/ratelimit"
)

func newMux(set *ratelimit.PolicySet, h *ui.Handler, m *metrics, redisClient *redis.Client) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.Demo)
	mux.HandleFunc("POST /{$}", h.Request)
	mux.HandleFunc("GET /about", h.About)

	// Demo routes mounted through the real middleware, one key strategy each:
	// redirects key by client IP, login keys only by client IP (never a
	// client-supplied header), and the API route keys by a bearer token when
	// present (stand-in for an auth layer) and falls back to client IP.
	mux.Handle("GET /r/{code}", m.wrap(ratelimit.PolicyMiddlewareWithKey(set, "redirects",
		func(r *http.Request) string { return ratelimit.ClientIP(r) },
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/about", http.StatusFound)
		}))))

	mux.Handle("POST /login", m.wrap(ratelimit.PolicyMiddlewareWithKey(set, "login",
		func(r *http.Request) string { return ratelimit.ClientIP(r) },
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprintln(w, "login attempt accepted (demo)")
		}))))

	mux.Handle("POST /api/links", m.wrap(ratelimit.PolicyMiddlewareWithKey(set, "api", demoAPIKey,
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintln(w, `{"code":"demo"}`)
		}))))

	mux.HandleFunc("GET /healthz", healthz(redisClient))
	mux.Handle("GET /metrics", m)
	return mux
}

func demoAPIKey(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if token, ok := strings.CutPrefix(auth, "Bearer "); ok {
		if token = strings.TrimSpace(token); token != "" {
			return "token:" + token
		}
	}
	return ratelimit.ClientIP(r)
}

func healthz(client *redis.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]string{"status": "ok", "backend": "in-memory"}
		if client != nil {
			resp["backend"] = "redis"
			ctx, cancel := context.WithTimeout(r.Context(), 500*time.Millisecond)
			defer cancel()
			if err := client.Ping(ctx).Err(); err != nil {
				resp["status"] = "degraded"
				resp["redis"] = "down"
			} else {
				resp["redis"] = "up"
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}
