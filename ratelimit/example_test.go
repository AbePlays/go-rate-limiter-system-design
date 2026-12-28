package ratelimit

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"
)

func ExampleNewFixedWindow() {
	limiter, err := NewFixedWindow(2, time.Minute)
	if err != nil {
		panic(err)
	}
	limiter.now = func() int64 { return 1_700_000_000 }

	for range 3 {
		d := limiter.Allow("203.0.113.7")
		fmt.Println(d.Allowed, d.Remaining)
	}
	// Output:
	// true 1
	// true 0
	// false 0
}

func ExampleNewTokenBucket() {
	limiter, err := NewTokenBucket(2, 1) // burst of 2, refill 1 token/sec
	if err != nil {
		panic(err)
	}
	now := int64(1_700_000_000)
	limiter.now = func() int64 { return now }
	limiter.store = NewMemStore(0, limiter.now)

	for range 3 {
		d := limiter.Allow("acct-7")
		fmt.Println(d.Allowed, d.Remaining, d.RetryAfter)
	}
	now++
	d := limiter.Allow("acct-7")
	fmt.Println(d.Allowed, d.Remaining)
	// Output:
	// true 1 0
	// true 0 0
	// false 0 1
	// true 0
}

type accountIDKey struct{}

// accountKey is a caller-supplied extractor: it reads the account identity
// put in the request context by the application's auth layer, not a client
// header, and falls back to the client IP for anonymous requests.
func accountKey(r *http.Request) string {
	if id, ok := r.Context().Value(accountIDKey{}).(string); ok {
		return id
	}
	return ClientIP(r)
}

func ExamplePolicyMiddlewareWithKey() {
	floor, err := NewFixedWindow(100, time.Minute)
	if err != nil {
		panic(err)
	}
	api, err := NewFixedWindow(2, time.Minute)
	if err != nil {
		panic(err)
	}
	floor.now = func() int64 { return 1_700_000_000 }
	api.now = func() int64 { return 1_700_000_000 }

	set := NewPolicySet(floor)
	set.Add("api", api)

	handler := PolicyMiddlewareWithKey(set, "api", accountKey,
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

	// The api_key header is ignored: accountKey uses the authenticated
	// identity from the request context instead.
	for _, id := range []string{"acct-1", "acct-1", "acct-1", "acct-2"} {
		req := httptest.NewRequest(http.MethodGet, "/api/links", nil)
		req = req.WithContext(context.WithValue(req.Context(), accountIDKey{}, id))
		req.Header.Set("api_key", "forged")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		fmt.Println(id, rec.Code)
	}
	// Output:
	// acct-1 200
	// acct-1 200
	// acct-1 429
	// acct-2 200
}
