package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/AbePlays/go-rate-limiter-system-design/internal/ui"
	"github.com/AbePlays/go-rate-limiter-system-design/ratelimit"
)

// ipFloorPerMinute is the per-IP backstop applied on top of every policy. It
// must stay above the highest sustained rate of any policy (redirects refills
// at 5/s = 300/min), otherwise the floor silently overrides that policy.
const ipFloorPerMinute = 600

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	hops := 0
	if v := os.Getenv("TRUSTED_PROXY_HOPS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			slog.Error("bad TRUSTED_PROXY_HOPS", "value", v)
			os.Exit(1)
		}
		hops = n
	}
	ratelimit.SetTrustedProxyHops(hops)
	slog.Info("client ip resolution", "trusted_proxy_hops", hops)

	specs, err := parsePolicySpecs(os.Environ())
	if err != nil {
		slog.Error("invalid policy config", "err", err)
		os.Exit(1)
	}

	var redisClient *redis.Client
	backend := "in-memory"
	if url := os.Getenv("REDIS_URL"); url != "" {
		opt, err := redis.ParseURL(url)
		if err != nil {
			slog.Error("bad REDIS_URL", "err", err)
			os.Exit(1)
		}
		redisClient = redis.NewClient(opt)
		pingCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err = redisClient.Ping(pingCtx).Err()
		cancel()
		if err != nil {
			// Do not crash-loop when Redis is unreachable at boot: limiters
			// fail closed by default (or fail open where configured), and the
			// app recovers when Redis comes back.
			slog.Warn("redis unreachable at startup; starting with fallback policy", "err", err)
		}
		backend = "redis"
	}

	set, algos, err := buildPolicySet(specs, redisClient)
	if err != nil {
		slog.Error("invalid policy config", "err", err)
		os.Exit(1)
	}
	slog.Info("policy backend", "backend", backend, "policies", len(specs))

	h := ui.New(set, policyNames(specs), algos)
	m := &metrics{}
	mux := newMux(set, h, m, redisClient)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	srv := &http.Server{
		Addr:         ":" + port,
		Handler:      mux,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		slog.Info("demo listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server failed", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		slog.Error("shutdown failed", "err", err)
	}
}
