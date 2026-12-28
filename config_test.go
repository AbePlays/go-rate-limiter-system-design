package main

import (
	"errors"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/AbePlays/go-rate-limiter-system-design/ratelimit"
)

func TestParsePolicySpecsDefaults(t *testing.T) {
	specs, err := parsePolicySpecs(nil)
	if err != nil {
		t.Fatalf("parse defaults: %v", err)
	}
	if got := policyNames(specs); len(got) != 3 || got[0] != "redirects" || got[1] != "login" || got[2] != "api" {
		t.Fatalf("default policy names = %v", got)
	}
	if specs[0].Algo != "token_bucket" || specs[0].Capacity != 20 || specs[0].Refill != 5 {
		t.Fatalf("redirects default = %+v", specs[0])
	}
	if specs[1].Algo != "sliding_window" || specs[1].Limit != 5 || specs[1].Window != time.Minute {
		t.Fatalf("login default = %+v", specs[1])
	}
	for _, s := range specs {
		if !s.FailClosed {
			t.Fatalf("policy %s must default to fail-closed", s.Name)
		}
	}
}

func TestParsePolicySpecsOverridesAndCustomPolicy(t *testing.T) {
	environ := []string{
		"POLICY_REDIRECTS_CAPACITY=10",
		"POLICY_REDIRECTS_REFILL_PER_SEC=1.5",
		"POLICY_REDIRECTS_FAIL_CLOSED=false",
		"POLICY_LOGIN_ALGO=fixed_window",
		"POLICY_LOGIN_LIMIT=3",
		"POLICY_LOGIN_WINDOW=30s",
		"POLICY_API_LIMIT=50",
		"POLICY_API_WINDOW=60",
		"POLICY_API_FAIL_CLOSED=true",
		"POLICY_EXPORT_ALGO=sliding_window",
		"POLICY_EXPORT_LIMIT=7",
		"POLICY_EXPORT_WINDOW=2m",
	}
	specs, err := parsePolicySpecs(environ)
	if err != nil {
		t.Fatalf("parse overrides: %v", err)
	}
	if got := policyNames(specs); len(got) != 4 || got[3] != "export" {
		t.Fatalf("policy names = %v, want redirects, login, api, export", got)
	}
	if specs[0].Capacity != 10 || specs[0].Refill != 1.5 || specs[0].FailClosed {
		t.Fatalf("redirects = %+v", specs[0])
	}
	if specs[1].Algo != "fixed_window" || specs[1].Limit != 3 || specs[1].Window != 30*time.Second {
		t.Fatalf("login = %+v", specs[1])
	}
	if specs[2].Limit != 50 || specs[2].Window != time.Minute || !specs[2].FailClosed {
		t.Fatalf("api = %+v", specs[2])
	}
	if specs[3].Algo != "sliding_window" || specs[3].Limit != 7 || specs[3].Window != 2*time.Minute {
		t.Fatalf("export = %+v", specs[3])
	}

	set, algos, err := buildPolicySet(specs, nil)
	if err != nil {
		t.Fatalf("build set: %v", err)
	}
	if algos["login"] != "fixed_window" || algos["export"] != "sliding_window" {
		t.Fatalf("algos = %v", algos)
	}
	if limit, ok := set.Limit("export"); !ok || limit != 7 {
		t.Fatalf("export limit = %d ok=%v", limit, ok)
	}
}

func TestParsePolicySpecsRejectsBadConfig(t *testing.T) {
	cases := []struct {
		name    string
		environ []string
	}{
		{"unknown algo", []string{"POLICY_LOGIN_ALGO=bogus"}},
		{"bad limit", []string{"POLICY_LOGIN_LIMIT=abc"}},
		{"zero limit", []string{"POLICY_LOGIN_LIMIT=0"}},
		{"sub-second window", []string{"POLICY_LOGIN_WINDOW=500ms"}},
		{"negative window", []string{"POLICY_LOGIN_WINDOW=-5s"}},
		{"bad capacity", []string{"POLICY_REDIRECTS_CAPACITY=0"}},
		{"bad refill", []string{"POLICY_REDIRECTS_REFILL_PER_SEC=-1"}},
		{"bad bool", []string{"POLICY_API_FAIL_CLOSED=maybe"}},
		{"unknown setting", []string{"POLICY_LOGIN_BOGUS=1"}},
		{"missing policy name", []string{"POLICY_LIMIT=5"}},
		{"new policy missing algo", []string{"POLICY_EXPORT_LIMIT=5"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parsePolicySpecs(tc.environ); err == nil {
				t.Fatalf("parsePolicySpecs(%v) succeeded, want error", tc.environ)
			}
		})
	}
}

func TestBuildPolicySetValidatesThroughConstructors(t *testing.T) {
	_, _, err := buildPolicySet([]policySpec{{Name: "broken", Algo: "sliding_window", Limit: 1, Window: 1500 * time.Millisecond}}, nil)
	if !errors.Is(err, ratelimit.ErrInvalidConfig) {
		t.Fatalf("build error = %v, want ErrInvalidConfig", err)
	}
}

func TestBuildPolicySetRedisFallbackIsPerPolicy(t *testing.T) {
	client := redis.NewClient(&redis.Options{
		Addr:        "127.0.0.1:1",
		MaxRetries:  -1,
		DialTimeout: 50 * time.Millisecond,
	})
	t.Cleanup(func() { _ = client.Close() })

	specs := []policySpec{
		{Name: "closed", Algo: "fixed_window", Limit: 1, Window: time.Minute, FailClosed: true},
		{Name: "open", Algo: "fixed_window", Limit: 1, Window: time.Minute, FailClosed: false},
	}
	set, _, err := buildPolicySet(specs, client)
	if err != nil {
		t.Fatal(err)
	}

	if d, _, ok := set.Allow("closed", "key", "ip"); !ok || d.Allowed || d.Fallback {
		t.Fatalf("fail-closed policy on dead Redis = %+v, want deny", d)
	}
	if d, _, ok := set.Allow("open", "key", "ip"); !ok || !d.Allowed || !d.Fallback {
		t.Fatalf("fail-open policy on dead Redis = %+v, want fallback allow", d)
	}
}
