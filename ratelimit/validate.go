package ratelimit

import (
	"errors"
	"fmt"
	"math"
	"time"
)

// ErrInvalidConfig is wrapped by constructor errors caused by an out-of-range
// parameter. Callers can match it with errors.Is.
var ErrInvalidConfig = errors.New("ratelimit: invalid config")

// validateWindow rejects window policies whose parameters cannot be
// represented by the tick-based window math. Windows must be at least one
// second and a whole number of seconds; sub-second or fractional-second
// windows would otherwise divide by zero or silently truncate.
func validateWindow(limit int, window time.Duration) error {
	if limit < 1 {
		return fmt.Errorf("%w: limit must be >= 1, got %d", ErrInvalidConfig, limit)
	}
	if window < time.Second {
		return fmt.Errorf("%w: window must be >= 1s, got %s", ErrInvalidConfig, window)
	}
	if window%time.Second != 0 {
		return fmt.Errorf("%w: window must be a whole number of seconds, got %s", ErrInvalidConfig, window)
	}
	return nil
}

// validateBucket rejects bucket policies that can never admit a request
// (capacity below one whole token) or that would divide by zero when
// computing Retry-After and TTL (non-positive refill).
func validateBucket(capacity, refill float64) error {
	if math.IsNaN(capacity) || math.IsInf(capacity, 0) || capacity < 1 {
		return fmt.Errorf("%w: capacity must be >= 1, got %v", ErrInvalidConfig, capacity)
	}
	if math.IsNaN(refill) || math.IsInf(refill, 0) || refill <= 0 {
		return fmt.Errorf("%w: refill must be > 0, got %v", ErrInvalidConfig, refill)
	}
	return nil
}
