package ratelimit

import (
	"maps"
	"net/http"
)

// Limiter is the decision contract shared by every policy algorithm,
// in-memory or Redis-backed.
type Limiter interface {
	Allow(key string) Decision
	Limit() int
}

// KeyFunc extracts the rate-limit identity for a request. Returning the client
// IP limits per client; returning an authenticated account or API key limits
// per identity. It is called on every request.
type KeyFunc func(r *http.Request) string

// Middleware limits every request by ClientIP using limiter. It sets the
// X-RateLimit-* headers on every response and answers 429 with Retry-After
// when the limit is exceeded.
func Middleware(limiter Limiter, next http.Handler) http.Handler {
	return MiddlewareWithKey(limiter, ClientIP, next)
}

// MiddlewareWithKey is Middleware with a caller-supplied key extractor. A nil
// key falls back to ClientIP. Use this when the rate-limit identity is not the
// client IP, e.g. a verified account or API key resolved by earlier middleware.
func MiddlewareWithKey(limiter Limiter, key KeyFunc, next http.Handler) http.Handler {
	if key == nil {
		key = ClientIP
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d := limiter.Allow(key(r))
		maps.Copy(w.Header(), Headers(limiter.Limit(), d))
		if !d.Allowed {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// PolicyMiddleware limits requests against the named policy and the set's
// per-IP floor, using Key (the api_key header when present, else ClientIP) as
// the policy key. Prefer PolicyMiddlewareWithKey when the route's identity is
// authenticated by the caller; a raw client header is not proof of identity.
func PolicyMiddleware(set *PolicySet, name string, next http.Handler) http.Handler {
	return PolicyMiddlewareWithKey(set, name, nil, next)
}

// PolicyMiddlewareWithKey is PolicyMiddleware with a caller-supplied key
// extractor for the named policy. The per-IP floor always uses ClientIP. A nil
// key falls back to Key. It answers 500 if the policy name is unknown.
func PolicyMiddlewareWithKey(set *PolicySet, name string, key KeyFunc, next http.Handler) http.Handler {
	if key == nil {
		key = func(r *http.Request) (k string) {
			k, _ = Key(r)
			return k
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d, limit, ok := set.Allow(name, key(r), ClientIP(r))
		if !ok {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		maps.Copy(w.Header(), Headers(limit, d))
		if !d.Allowed {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}
