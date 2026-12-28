package ratelimit

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestWindowConstructorsRejectInvalidConfig(t *testing.T) {
	client := redis.NewClient(&redis.Options{Addr: "localhost:1"})

	cases := []struct {
		name   string
		limit  int
		window time.Duration
	}{
		{"zero limit", 0, time.Minute},
		{"negative limit", -1, time.Minute},
		{"zero window", 1, 0},
		{"negative window", 1, -time.Second},
		{"sub-second window", 1, 500 * time.Millisecond},
		{"fractional-second window", 1, 1500 * time.Millisecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if l, err := NewFixedWindow(tc.limit, tc.window); l != nil || !errors.Is(err, ErrInvalidConfig) {
				t.Errorf("NewFixedWindow(%d, %s) = (%v, %v), want nil, ErrInvalidConfig", tc.limit, tc.window, l, err)
			}
			if l, err := NewSlidingWindow(tc.limit, tc.window); l != nil || !errors.Is(err, ErrInvalidConfig) {
				t.Errorf("NewSlidingWindow(%d, %s) = (%v, %v), want nil, ErrInvalidConfig", tc.limit, tc.window, l, err)
			}
			if l, err := NewRedisFixedWindow(client, tc.limit, tc.window); l != nil || !errors.Is(err, ErrInvalidConfig) {
				t.Errorf("NewRedisFixedWindow(%d, %s) = (%v, %v), want nil, ErrInvalidConfig", tc.limit, tc.window, l, err)
			}
			if l, err := NewRedisSlidingWindow(client, tc.limit, tc.window); l != nil || !errors.Is(err, ErrInvalidConfig) {
				t.Errorf("NewRedisSlidingWindow(%d, %s) = (%v, %v), want nil, ErrInvalidConfig", tc.limit, tc.window, l, err)
			}
		})
	}
}

func TestBucketConstructorsRejectInvalidConfig(t *testing.T) {
	client := redis.NewClient(&redis.Options{Addr: "localhost:1"})

	cases := []struct {
		name     string
		capacity float64
		refill   float64
	}{
		{"zero capacity", 0, 1},
		{"negative capacity", -1, 1},
		{"capacity below one", 0.5, 1},
		{"NaN capacity", math.NaN(), 1},
		{"infinite capacity", math.Inf(1), 1},
		{"zero refill", 1, 0},
		{"negative refill", 1, -1},
		{"NaN refill", 1, math.NaN()},
		{"infinite refill", 1, math.Inf(1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if l, err := NewTokenBucket(tc.capacity, tc.refill); l != nil || !errors.Is(err, ErrInvalidConfig) {
				t.Errorf("NewTokenBucket(%v, %v) = (%v, %v), want nil, ErrInvalidConfig", tc.capacity, tc.refill, l, err)
			}
			if l, err := NewRedisTokenBucket(client, tc.capacity, tc.refill); l != nil || !errors.Is(err, ErrInvalidConfig) {
				t.Errorf("NewRedisTokenBucket(%v, %v) = (%v, %v), want nil, ErrInvalidConfig", tc.capacity, tc.refill, l, err)
			}
		})
	}
}

func TestRedisConstructorsRejectNilClient(t *testing.T) {
	if l, err := NewRedisFixedWindow(nil, 1, time.Second); l != nil || !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("NewRedisFixedWindow nil client = (%v, %v), want nil, ErrInvalidConfig", l, err)
	}
	if l, err := NewRedisSlidingWindow(nil, 1, time.Second); l != nil || !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("NewRedisSlidingWindow nil client = (%v, %v), want nil, ErrInvalidConfig", l, err)
	}
	if l, err := NewRedisTokenBucket(nil, 1, 1); l != nil || !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("NewRedisTokenBucket nil client = (%v, %v), want nil, ErrInvalidConfig", l, err)
	}
}

func TestConstructorsRejectNilStoreOption(t *testing.T) {
	if l, err := NewFixedWindow(1, time.Second, WithFixedStore(nil)); l != nil || !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("fixed nil store = (%v, %v), want nil, ErrInvalidConfig", l, err)
	}
	if l, err := NewSlidingWindow(1, time.Second, WithSlidingStore(nil)); l != nil || !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("sliding nil store = (%v, %v), want nil, ErrInvalidConfig", l, err)
	}
	if l, err := NewTokenBucket(1, 1, WithBucketStore(nil)); l != nil || !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("bucket nil store = (%v, %v), want nil, ErrInvalidConfig", l, err)
	}
}

func TestConstructorsAcceptBoundaryValues(t *testing.T) {
	client := redis.NewClient(&redis.Options{Addr: "localhost:1"})
	if _, err := NewFixedWindow(1, time.Second); err != nil {
		t.Errorf("fixed boundary config rejected: %v", err)
	}
	if _, err := NewSlidingWindow(1, time.Second); err != nil {
		t.Errorf("sliding boundary config rejected: %v", err)
	}
	if _, err := NewTokenBucket(1, 0.001); err != nil {
		t.Errorf("bucket boundary config rejected: %v", err)
	}
	if _, err := NewRedisFixedWindow(client, 1, time.Second); err != nil {
		t.Errorf("redis fixed boundary config rejected: %v", err)
	}
	if _, err := NewRedisSlidingWindow(client, 1, time.Second); err != nil {
		t.Errorf("redis sliding boundary config rejected: %v", err)
	}
	if _, err := NewRedisTokenBucket(client, 1, 0.001); err != nil {
		t.Errorf("redis bucket boundary config rejected: %v", err)
	}
}
