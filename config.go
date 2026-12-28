package main

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/AbePlays/go-rate-limiter-system-design/ratelimit"
)

// policySpec is one named policy loaded from defaults plus POLICY_<name>_*
// environment variables.
type policySpec struct {
	Name       string
	Algo       string
	Limit      int
	Window     time.Duration
	Capacity   float64
	Refill     float64
	FailClosed bool
}

func defaultPolicySpecs() []policySpec {
	return []policySpec{
		{Name: "redirects", Algo: "token_bucket", Capacity: 20, Refill: 5, FailClosed: true},
		{Name: "login", Algo: "sliding_window", Limit: 5, Window: time.Minute, FailClosed: true},
		{Name: "api", Algo: "sliding_window", Limit: 100, Window: time.Minute, FailClosed: true},
	}
}

var policyEnvSuffixes = []struct {
	suffix string
	field  string
}{
	{"_REFILL_PER_SEC", "refill"},
	{"_FAIL_CLOSED", "fail_closed"},
	{"_CAPACITY", "capacity"},
	{"_WINDOW", "window"},
	{"_LIMIT", "limit"},
	{"_ALGO", "algo"},
}

// parsePolicySpecs builds the policy list from defaults (redirects, login,
// api) and POLICY_<name>_* overrides. A POLICY_<name>_ALGO for an unknown name
// creates a custom policy; its other fields must then be supplied too.
func parsePolicySpecs(environ []string) ([]policySpec, error) {
	overrides := make(map[string]map[string]string)
	envKeys := make(map[string]map[string]string)
	for _, entry := range environ {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || !strings.HasPrefix(key, "POLICY_") {
			continue
		}
		rest := strings.TrimPrefix(key, "POLICY_")
		matched := false
		for _, s := range policyEnvSuffixes {
			if !strings.HasSuffix(rest, s.suffix) {
				continue
			}
			n := strings.ToLower(strings.TrimSuffix(rest, s.suffix))
			if n == "" {
				return nil, fmt.Errorf("%s: missing policy name", key)
			}
			if overrides[n] == nil {
				overrides[n] = make(map[string]string)
				envKeys[n] = make(map[string]string)
			}
			overrides[n][s.field] = value
			envKeys[n][s.field] = key
			matched = true
			break
		}
		if !matched {
			return nil, fmt.Errorf("%s: unknown policy setting", key)
		}
	}

	defaults := defaultPolicySpecs()
	known := make(map[string]policySpec, len(defaults))
	for _, d := range defaults {
		known[d.Name] = d
	}

	var extra []string
	for name := range overrides {
		if _, ok := known[name]; !ok {
			extra = append(extra, name)
		}
	}
	sort.Strings(extra)

	names := make([]string, 0, len(defaults)+len(extra))
	for _, d := range defaults {
		names = append(names, d.Name)
	}
	names = append(names, extra...)

	specs := make([]policySpec, 0, len(names))
	for _, name := range names {
		spec, ok := known[name]
		if !ok {
			spec = policySpec{Name: name}
		}
		// Policy specs default to fail-closed; env can opt a policy out with
		// POLICY_<name>_FAIL_CLOSED=false (which enables fail-open).
		spec.FailClosed = true
		values := overrides[name]
		keys := envKeys[name]

		if v, ok := values["algo"]; ok {
			algo := strings.TrimSpace(v)
			switch algo {
			case "fixed_window", "sliding_window", "token_bucket":
				spec.Algo = algo
			default:
				return nil, fmt.Errorf("%s=%q: algo must be fixed_window, sliding_window, or token_bucket", keys["algo"], v)
			}
		}
		if spec.Algo == "" {
			return nil, fmt.Errorf("new policy %q needs POLICY_%s_ALGO", name, strings.ToUpper(name))
		}

		if v, ok := values["limit"]; ok {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return nil, fmt.Errorf("%s=%q: %w", keys["limit"], v, err)
			}
			spec.Limit = n
		}
		if v, ok := values["window"]; ok {
			d, err := parseWindow(strings.TrimSpace(v))
			if err != nil {
				return nil, fmt.Errorf("%s=%q: %w", keys["window"], v, err)
			}
			spec.Window = d
		}
		if v, ok := values["capacity"]; ok {
			f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil {
				return nil, fmt.Errorf("%s=%q: %w", keys["capacity"], v, err)
			}
			spec.Capacity = f
		}
		if v, ok := values["refill"]; ok {
			f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil {
				return nil, fmt.Errorf("%s=%q: %w", keys["refill"], v, err)
			}
			spec.Refill = f
		}
		if v, ok := values["fail_closed"]; ok {
			b, err := strconv.ParseBool(strings.TrimSpace(v))
			if err != nil {
				return nil, fmt.Errorf("%s=%q: %w", keys["fail_closed"], v, err)
			}
			spec.FailClosed = b
		}

		if err := validatePolicySpec(spec); err != nil {
			return nil, fmt.Errorf("policy %s: %w", name, err)
		}
		specs = append(specs, spec)
	}
	return specs, nil
}

// parseWindow accepts a Go duration ("1m", "30s") or a plain integer number
// of seconds ("60").
func parseWindow(v string) (time.Duration, error) {
	if _, err := strconv.ParseInt(v, 10, 64); err == nil {
		return time.ParseDuration(v + "s")
	}
	return time.ParseDuration(v)
}

func validatePolicySpec(s policySpec) error {
	switch s.Algo {
	case "fixed_window", "sliding_window":
		if s.Limit < 1 {
			return fmt.Errorf("limit must be >= 1, got %d", s.Limit)
		}
		if s.Window < time.Second {
			return fmt.Errorf("window must be >= 1s, got %s", s.Window)
		}
		if s.Window%time.Second != 0 {
			return fmt.Errorf("window must be a whole number of seconds, got %s", s.Window)
		}
	case "token_bucket":
		if math.IsNaN(s.Capacity) || math.IsInf(s.Capacity, 0) || s.Capacity < 1 {
			return fmt.Errorf("capacity must be >= 1, got %v", s.Capacity)
		}
		if math.IsNaN(s.Refill) || math.IsInf(s.Refill, 0) || s.Refill <= 0 {
			return fmt.Errorf("refill must be > 0, got %v", s.Refill)
		}
	default:
		return fmt.Errorf("unknown algo %q", s.Algo)
	}
	return nil
}

func policyNames(specs []policySpec) []string {
	names := make([]string, len(specs))
	for i, s := range specs {
		names[i] = s.Name
	}
	return names
}

// buildPolicySet builds the floor and every named policy in-memory when
// client is nil, or Redis-backed otherwise. It returns a name -> algo map for
// the demo UI.
func buildPolicySet(specs []policySpec, client *redis.Client) (*ratelimit.PolicySet, map[string]string, error) {
	var floor ratelimit.Limiter
	var err error
	if client == nil {
		floor, err = ratelimit.NewFixedWindow(ipFloorPerMinute, time.Minute)
	} else {
		floor, err = ratelimit.NewRedisFixedWindow(client, ipFloorPerMinute, time.Minute)
		// Let each named policy make the failure decision: policies default
		// to fail-closed, and only ones set to fail-open should allow.
		if fo, ok := floor.(interface{ SetFailOpen(bool) }); ok {
			fo.SetFailOpen(true)
		}
	}
	if err != nil {
		return nil, nil, fmt.Errorf("floor policy: %w", err)
	}

	set := ratelimit.NewPolicySet(floor)
	algos := make(map[string]string, len(specs))
	for _, spec := range specs {
		var l ratelimit.Limiter
		switch spec.Algo {
		case "fixed_window":
			if client == nil {
				l, err = ratelimit.NewFixedWindow(spec.Limit, spec.Window)
			} else {
				l, err = ratelimit.NewRedisFixedWindow(client, spec.Limit, spec.Window)
			}
		case "sliding_window":
			if client == nil {
				l, err = ratelimit.NewSlidingWindow(spec.Limit, spec.Window)
			} else {
				l, err = ratelimit.NewRedisSlidingWindow(client, spec.Limit, spec.Window)
			}
		case "token_bucket":
			if client == nil {
				l, err = ratelimit.NewTokenBucket(spec.Capacity, spec.Refill)
			} else {
				l, err = ratelimit.NewRedisTokenBucket(client, spec.Capacity, spec.Refill)
			}
		default:
			return nil, nil, fmt.Errorf("policy %s: unknown algo %q", spec.Name, spec.Algo)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("policy %s: %w", spec.Name, err)
		}
		if spec.FailClosed {
			if fc, ok := l.(interface{ SetFailClosed(bool) }); ok {
				fc.SetFailClosed(true)
			}
		} else {
			if fo, ok := l.(interface{ SetFailOpen(bool) }); ok {
				fo.SetFailOpen(true)
			}
		}
		set.Add(spec.Name, l)
		algos[spec.Name] = spec.Algo
	}
	return set, algos, nil
}
