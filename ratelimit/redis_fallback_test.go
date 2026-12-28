package ratelimit

import (
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func deadClient() *redis.Client {
	return redis.NewClient(&redis.Options{
		Addr:        "localhost:6390",
		MaxRetries:  -1,
		DialTimeout: 50 * time.Millisecond,
	})
}

func TestRedisFailClosedByDefault(t *testing.T) {
	client := deadClient()
	t.Cleanup(func() { _ = client.Close() })

	limiters := []struct {
		name string
		l    Limiter
	}{
		{"fixed", mustRedisFixed(t, client, 2, time.Minute)},
		{"sliding", mustRedisSliding(t, client, 2, time.Minute)},
		{"bucket", mustRedisBucket(t, client, 2, 1)},
	}
	for _, tc := range limiters {
		t.Run(tc.name, func(t *testing.T) {
			d := tc.l.Allow("ip")
			if d.Allowed || d.Fallback {
				t.Fatalf("expected hard deny on store error, got %+v", d)
			}
			h := Headers(tc.l.Limit(), d)
			if h.Get("Retry-After") == "" {
				t.Fatal("fail-closed deny must carry Retry-After")
			}
			if h.Get("X-RateLimit-Fallback") != "" {
				t.Fatal("fail-closed deny must not set fallback header")
			}
		})
	}
}

func TestRedisFailOpenOptIn(t *testing.T) {
	client := deadClient()
	t.Cleanup(func() { _ = client.Close() })

	fixed := mustRedisFixed(t, client, 2, time.Minute)
	fixed.SetFailOpen(true)

	sliding := mustRedisSliding(t, client, 2, time.Minute)
	sliding.SetFailClosed(false)

	bucket := mustRedisBucket(t, client, 2, 1)
	bucket.SetFailOpen(true)

	for name, l := range map[string]Limiter{"fixed": fixed, "sliding": sliding, "bucket": bucket} {
		d := l.Allow("ip")
		if !d.Allowed || !d.Fallback {
			t.Fatalf("%s: expected opt-in fallback allow, got %+v", name, d)
		}
		if h := Headers(l.Limit(), d); h.Get("X-RateLimit-Fallback") != "true" {
			t.Fatalf("%s: expected fallback header, got %v", name, h)
		}
	}

	fixed.SetFailClosed(true)
	if d := fixed.Allow("ip"); d.Allowed || d.Fallback {
		t.Fatalf("SetFailClosed(true) must restore deny, got %+v", d)
	}
}
