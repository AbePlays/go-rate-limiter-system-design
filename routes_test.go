package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/AbePlays/go-rate-limiter-system-design/internal/ui"
)

func newTestMux(t *testing.T, specs []policySpec, client *redis.Client) (*http.ServeMux, *metrics, error) {
	t.Helper()
	set, algos, err := buildPolicySet(specs, client)
	if err != nil {
		return nil, nil, err
	}
	h := ui.New(set, policyNames(specs), algos)
	m := &metrics{}
	return newMux(set, h, m, client), m, nil
}

func TestHealthzInMemory(t *testing.T) {
	mux, _, err := newTestMux(t, defaultPolicySpecs(), nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz status = %d", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode healthz: %v", err)
	}
	if body["status"] != "ok" || body["backend"] != "in-memory" {
		t.Fatalf("healthz body = %v", body)
	}
}

func TestHealthzDegradedWhenRedisDown(t *testing.T) {
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })

	mux, _, err := newTestMux(t, defaultPolicySpecs(), client)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz should stay 200 while degraded, got %d", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode healthz: %v", err)
	}
	if body["status"] != "degraded" || body["backend"] != "redis" || body["redis"] != "down" {
		t.Fatalf("healthz body = %v", body)
	}
}

func TestDemoRoutesUseMiddlewareAndMetrics(t *testing.T) {
	specs := []policySpec{
		{Name: "redirects", Algo: "fixed_window", Limit: 1, Window: time.Minute},
		{Name: "login", Algo: "fixed_window", Limit: 1, Window: time.Minute},
		{Name: "api", Algo: "fixed_window", Limit: 2, Window: time.Minute},
	}
	mux, m, err := newTestMux(t, specs, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Redirect route: allowed then 429, keyed by IP.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/r/abc", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("X-RateLimit-Limit") != "1" {
		t.Fatalf("first redirect: status=%d headers=%v", rec.Code, rec.Header())
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/r/abc", nil))
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("second redirect: expected 429 + Retry-After, got %d headers=%v", rec.Code, rec.Header())
	}

	// Login route: rotating api_key must not bypass the per-IP policy.
	for i, want := range []int{http.StatusOK, http.StatusTooManyRequests} {
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("user=a&pass=b"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("api_key", "forged-"+string(rune('a'+i)))
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("login request %d: status=%d, want %d", i+1, rec.Code, want)
		}
	}

	// API route: bearer token is the key; two tokens get separate quotas.
	for i, tc := range []struct {
		token string
		want  int
	}{
		{"token-a", http.StatusCreated},
		{"token-a", http.StatusCreated},
		{"token-a", http.StatusTooManyRequests},
		{"token-b", http.StatusCreated},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/links", strings.NewReader(`{"url":"https://example.com"}`))
		req.Header.Set("Authorization", "Bearer "+tc.token)
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("api request %d (%s): status=%d, want %d", i+1, tc.token, rec.Code, tc.want)
		}
	}

	if got := m.rateLimited.Load(); got != 3 {
		t.Fatalf("rate_limited_total = %d, want 3", got)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "rate_limited_total 3\n") || !strings.Contains(body, "fallback_allow_total 0\n") {
		t.Fatalf("metrics response status=%d body:\n%s", rec.Code, body)
	}
}

func TestMetricsWrapCountsFallback(t *testing.T) {
	m := &metrics{}
	h := m.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Fallback", "true")
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/r/x", nil))
	if got := m.fallbackAllowed.Load(); got != 1 {
		t.Fatalf("fallback_allow_total = %d, want 1", got)
	}
	if got := m.rateLimited.Load(); got != 0 {
		t.Fatalf("rate_limited_total = %d, want 0", got)
	}
}

func TestDemoUIRendersConfiguredPolicies(t *testing.T) {
	mux, _, err := newTestMux(t, defaultPolicySpecs(), nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="p-redirects"`) {
		t.Fatalf("demo page status=%d body missing policy card", rec.Code)
	}

	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("policy=login&key=1.2.3.4&action=single"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Last decision") {
		t.Fatalf("demo POST status=%d missing decision block", rec.Code)
	}
}
