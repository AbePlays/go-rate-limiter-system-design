// Package ratelimit provides HTTP rate limiting with fixed-window,
// sliding-window counter, and token-bucket algorithms, backed either by
// in-memory state or by Redis.
//
// # Quick start
//
// Build a PolicySet with a per-IP floor and named policies, then mount the
// middleware on the routes that need limiting:
//
//	floor, err := ratelimit.NewFixedWindow(600, time.Minute)
//	if err != nil {
//		return err
//	}
//	redirects, err := ratelimit.NewTokenBucket(20, 5)
//	if err != nil {
//		return err
//	}
//	set := ratelimit.NewPolicySet(floor)
//	set.Add("redirects", redirects)
//
//	mux.Handle("/r/", ratelimit.PolicyMiddlewareWithKey(set, "redirects",
//		func(r *http.Request) string { return ratelimit.ClientIP(r) },
//		redirectHandler))
//
// PolicyMiddleware uses Key (the api_key header when present, else ClientIP)
// and the set's per-IP floor. PolicyMiddlewareWithKey lets the caller choose
// the per-policy identity, such as an account or API key verified by the
// application; the per-IP floor always uses ClientIP. Middleware and
// MiddlewareWithKey apply a single Limiter without a policy set.
//
// # Configuration and errors
//
// Constructors validate their parameters and return an error wrapping
// ErrInvalidConfig when a value is out of range: window policies need
// limit >= 1 and a window of at least one second in whole seconds; bucket
// policies need a finite capacity >= 1 and finite refill > 0. Redis
// constructors also reject a nil client, and in-memory constructors reject a
// nil store supplied through options.
//
// In-memory limiters keep state in the current process; use the Redis-backed
// limiters (NewRedisFixedWindow, NewRedisSlidingWindow,
// NewRedisTokenBucket) to share state across instances. Redis limiters use
// atomic Lua scripts and fail closed on Redis errors by default: requests are
// denied with 429 + Retry-After when the store is unavailable. Call
// SetFailOpen(true) (or SetFailClosed(false)) on a Redis limiter to allow
// requests during an outage instead, with X-RateLimit-Fallback: true. When a
// PolicySet uses a Redis-backed floor and some policies opt into fail-open,
// opt the floor into fail-open too, otherwise the floor denies first.
//
// # Responses
//
// Requests through the middleware receive X-RateLimit-Limit,
// X-RateLimit-Remaining, and X-RateLimit-Reset headers. Denied requests get
// 429 Too Many Requests with Retry-After. Fail-open admissions during a Redis
// outage include X-RateLimit-Fallback: true.
package ratelimit
