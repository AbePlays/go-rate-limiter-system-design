package ratelimit

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClientIP(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		forwarded  string
		hops       int
		want       string
	}{
		{"untrusted ignores forwarded header", "9.9.9.9:1234", "1.2.3.4", 0, "9.9.9.9"},
		{"one hop reads rightmost", "10.0.0.1:1234", "1.2.3.4", 1, "1.2.3.4"},
		{"one hop ignores client-forged prefix", "10.0.0.1:1234", "6.6.6.6, 1.2.3.4", 1, "1.2.3.4"},
		{"two hops skips the inner proxy", "10.0.0.1:1234", "1.2.3.4, 10.0.0.2", 2, "1.2.3.4"},
		{"chain shorter than hops falls back to peer", "10.0.0.1:1234", "1.2.3.4", 2, "10.0.0.1"},
		{"garbage entry falls back to peer", "10.0.0.1:1234", "not-an-ip", 1, "10.0.0.1"},
		{"ipv6 is normalized", "10.0.0.1:1234", "2001:DB8:0:0:0:0:0:1", 1, "2001:db8::1"},
		{"no header strips port", "1.2.3.4:56789", "", 0, "1.2.3.4"},
		{"trusted but no header uses peer", "1.2.3.4:56789", "", 1, "1.2.3.4"},
		{"malformed remote addr passes through", "not-an-addr", "", 0, "not-an-addr"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			SetTrustedProxyHops(tt.hops)
			t.Cleanup(func() { SetTrustedProxyHops(0) })

			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tt.remoteAddr
			if tt.forwarded != "" {
				r.Header.Set("X-Forwarded-For", tt.forwarded)
			}
			if got := ClientIP(r); got != tt.want {
				t.Fatalf("ClientIP() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestClientIPJoinsRepeatedForwardedHeaders(t *testing.T) {
	SetTrustedProxyHops(1)
	t.Cleanup(func() { SetTrustedProxyHops(0) })

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.1:1234"
	r.Header.Add("X-Forwarded-For", "6.6.6.6")
	r.Header.Add("X-Forwarded-For", "1.2.3.4")
	if got := ClientIP(r); got != "1.2.3.4" {
		t.Fatalf("ClientIP() = %q, want 1.2.3.4", got)
	}
}

func TestForgedForwardedForCannotEvadeLimit(t *testing.T) {
	SetTrustedProxyHops(0)
	h := Middleware(mustFixed(t, 1, time.Minute), http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

	var last int
	for i := range 3 {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("1.1.1.%d", i))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		last = rec.Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("rotating X-Forwarded-For evaded the limit: last status %d", last)
	}
}

func TestHeaders(t *testing.T) {
	allow := Headers(10, Decision{Allowed: true, Remaining: 7, ResetAt: 999})
	if allow.Get("X-RateLimit-Limit") != "10" || allow.Get("X-RateLimit-Remaining") != "7" || allow.Get("X-RateLimit-Reset") != "999" {
		t.Fatalf("allow headers wrong: %v", allow)
	}
	if allow.Get("Retry-After") != "" {
		t.Fatalf("allow must not set Retry-After, got %q", allow.Get("Retry-After"))
	}
	deny := Headers(10, Decision{Allowed: false, Remaining: 0, ResetAt: 999, RetryAfter: 17})
	if deny.Get("Retry-After") != "17" {
		t.Fatalf("deny must set Retry-After=17, got %q", deny.Get("Retry-After"))
	}
}

func TestPolicyMiddleware(t *testing.T) {
	set := NewPolicySet(mustFixed(t, 1, time.Minute)) // floor: 1/min per IP
	set.Add("login", mustFixed(t, 100, time.Minute))  // roomy key policy

	reached := false
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true })
	h := PolicyMiddleware(set, "login", inner)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !reached {
		t.Fatalf("expected passthrough, got %d reached=%v", rec.Code, reached)
	}

	reached = false
	for range 3 {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("api_key", "fake")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
	}
	if rec.Code != http.StatusTooManyRequests || reached {
		t.Fatalf("expected floor 429 without passthrough, got %d reached=%v", rec.Code, reached)
	}

	rec = httptest.NewRecorder()
	PolicyMiddleware(set, "nope", inner).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("unknown policy: expected 500, got %d", rec.Code)
	}
}

func TestMiddleware(t *testing.T) {
	reached := false
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true })
	h := Middleware(mustFixed(t, 2, time.Minute), inner)

	for i := range 2 {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		if rec.Code != http.StatusOK || !reached {
			t.Fatalf("request %d: expected passthrough, got %d reached=%v", i+1, rec.Code, reached)
		}
		if rec.Header().Get("X-RateLimit-Remaining") == "" {
			t.Fatal("allowed response missing limit headers")
		}
		reached = false
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("deny missing Retry-After")
	}
	if reached {
		t.Fatal("denied request reached the inner handler")
	}
}

func TestPolicyMiddlewareWithKeyUsesCallerIdentity(t *testing.T) {
	set := NewPolicySet(mustFixed(t, 100, time.Minute))
	set.Add("login", mustFixed(t, 1, time.Minute))

	h := PolicyMiddlewareWithKey(set, "login", func(r *http.Request) string {
		return r.Header.Get("X-Account")
	}, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Account", "acct-1")
	req.Header.Set("api_key", "forged-1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("first request for acct-1: expected 200, got %d", rec.Code)
	}

	// Rotating the unverified api_key header must not buy a fresh bucket:
	// the caller's extractor identifies both requests as acct-1.
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Account", "acct-1")
	req.Header.Set("api_key", "forged-2")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second request for acct-1 with rotated api_key: expected 429, got %d", rec.Code)
	}
}

func TestPolicyMiddlewareWithKeyNilFallsBackToKey(t *testing.T) {
	set := NewPolicySet(mustFixed(t, 100, time.Minute))
	set.Add("login", mustFixed(t, 1, time.Minute))

	h := PolicyMiddlewareWithKey(set, "login", nil, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

	for _, key := range []string{"a", "b"} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("api_key", key)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("api_key %q: expected 200, got %d", key, rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("api_key", "a")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("repeated api_key a: expected 429, got %d", rec.Code)
	}
}

func TestPolicyMiddlewareWithKeyFloorStillUsesIP(t *testing.T) {
	set := NewPolicySet(mustFixed(t, 1, time.Minute))
	set.Add("api", mustFixed(t, 100, time.Minute))

	h := PolicyMiddlewareWithKey(set, "api", func(r *http.Request) string {
		return r.Header.Get("X-Account")
	}, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

	for i, account := range []string{"acct-1", "acct-2"} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "203.0.113.7:1234"
		req.Header.Set("X-Account", account)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		want := http.StatusOK
		if i == 1 {
			want = http.StatusTooManyRequests
		}
		if rec.Code != want {
			t.Fatalf("request %d (%s): expected %d, got %d", i+1, account, want, rec.Code)
		}
	}
}

func TestMiddlewareWithKey(t *testing.T) {
	limiter := mustFixed(t, 1, time.Minute)
	h := MiddlewareWithKey(limiter, func(r *http.Request) string {
		return r.Header.Get("X-Tenant")
	}, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

	for _, tenant := range []string{"t1", "t2"} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("X-Tenant", tenant)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("tenant %q: expected 200, got %d", tenant, rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Tenant", "t1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("repeated tenant t1: expected 429, got %d", rec.Code)
	}
}

func TestMiddlewareWithKeyNilFallsBackToClientIP(t *testing.T) {
	h := MiddlewareWithKey(mustFixed(t, 1, time.Minute), nil, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "203.0.113.7:1234"
	req.Header.Set("X-Tenant", "t1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("first request: expected 200, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "203.0.113.7:1234"
	req.Header.Set("X-Tenant", "t2")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second request from same IP: expected 429, got %d", rec.Code)
	}
}
