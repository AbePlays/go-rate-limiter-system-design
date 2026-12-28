package ratelimit

import (
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func mustFixed(t *testing.T, limit int, window time.Duration, opts ...FixedOption) *FixedWindow {
	t.Helper()
	l, err := NewFixedWindow(limit, window, opts...)
	if err != nil {
		t.Fatalf("NewFixedWindow(%d, %s): %v", limit, window, err)
	}
	return l
}

func mustSliding(t *testing.T, limit int, window time.Duration, opts ...SlidingOption) *SlidingWindow {
	t.Helper()
	l, err := NewSlidingWindow(limit, window, opts...)
	if err != nil {
		t.Fatalf("NewSlidingWindow(%d, %s): %v", limit, window, err)
	}
	return l
}

func mustBucket(t *testing.T, capacity, refill float64, opts ...BucketOption) *TokenBucket {
	t.Helper()
	l, err := NewTokenBucket(capacity, refill, opts...)
	if err != nil {
		t.Fatalf("NewTokenBucket(%v, %v): %v", capacity, refill, err)
	}
	return l
}

func mustRedisFixed(t *testing.T, client *redis.Client, limit int, window time.Duration) *RedisFixedWindow {
	t.Helper()
	l, err := NewRedisFixedWindow(client, limit, window)
	if err != nil {
		t.Fatalf("NewRedisFixedWindow(%d, %s): %v", limit, window, err)
	}
	return l
}

func mustRedisSliding(t *testing.T, client *redis.Client, limit int, window time.Duration) *RedisSlidingWindow {
	t.Helper()
	l, err := NewRedisSlidingWindow(client, limit, window)
	if err != nil {
		t.Fatalf("NewRedisSlidingWindow(%d, %s): %v", limit, window, err)
	}
	return l
}

func mustRedisBucket(t *testing.T, client *redis.Client, capacity, refill float64) *RedisTokenBucket {
	t.Helper()
	l, err := NewRedisTokenBucket(client, capacity, refill)
	if err != nil {
		t.Fatalf("NewRedisTokenBucket(%v, %v): %v", capacity, refill, err)
	}
	return l
}
