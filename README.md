# Go Rate Limiter – System Design

A production-shaped rate limiter built in Go. This project focuses on **system design maturity** — algorithm trade-offs, shared state, fail-open vs fail-closed, and honest edge cases — rather than just a working demo.

**Live:** https://go-rate-limiter-system-design.onrender.com/

## Goal

Build a rate limiter that demonstrates real backend engineering judgment:

- Multiple algorithms with understood trade-offs, not one magic middleware
- Correct behavior under multi-instance deployment (shared state)
- Explicit failure semantics when the store is down
- A drop-in `net/http` middleware the URL shortener can actually import
- A simple, usable web interface — no JavaScript

## Requirements

### Functional

- Allow or deny a request against a named policy — window policies carry `{ limit, window }`, bucket policies carry `{ capacity, refill_per_sec }`, each tagged with its `algorithm`
- Per-IP and per-key policies, route-based selection
- Standard headers on every response: `X-RateLimit-Limit`, `X-RateLimit-Remaining`, `X-RateLimit-Reset`
- `429 + Retry-After` on deny
- Demo UI showing live bucket/counter state

### Non-Functional

- Single-digit millisecond overhead on the allow path
- Multi-instance safe: two processes never double-admit while the store is healthy
- Store outage degrades explicitly (fail-closed by default; per-policy opt-in fail-open with log + fallback header)
- Memory bounded under adversarial key cardinality (eviction + TTL, never unbounded maps)

### Out of Scope (v1)

- Distributed consensus / custom gossip between instances (Redis is the shared state)
- Per-user quotas tied to billing (that's the Auth project's problem)
- Analytics dashboards beyond the demo UI
- User accounts / authentication (separate project)

## High-Level Architecture

```
Browser / Client
    │
    ▼
Go App Server (demo API + middleware, single process v1)
    │
    ├──► In-memory store (stages 1–2)
    │
    └──► Redis (stage 3+, shared counter state)
```

**Core principles:**

- The limiter is a decision function: `Allow(key) → (allowed, remaining, reset, retryAfter)`
- Counting must be atomic at the store — check-then-set in app code double-admits under concurrency
- The app server stays stateless in stage 3+: all counter state lives in Redis with TTLs
- Fail-closed is the default on store errors; fail-open is an explicit per-policy opt-in, not an accident

### Flow Charts

Request flow:

```mermaid
flowchart LR
  C["Client"] --> M["Middleware: extract key"]
  M --> P["Policy lookup (route)"]
  P --> S["Store: atomic allow?"]
  S -->|yes| H["Handler + limit headers"]
  S -->|no| R["429 + Retry-After"]
```

Middleware sequence:

```mermaid
sequenceDiagram
  participant C as Client
  participant M as Middleware
  participant R as Redis
  participant H as Handler
  C->>M: GET /r/abc
  M->>M: key = api_key or client IP
  M->>R: Lua allow() — fixed-window shape shown: increment + expire, atomic
  R-->>M: allowed, remaining, reset
  alt allowed
    M->>H: serve
    H-->>C: 302 + X-RateLimit-*
  else denied
    M-->>C: 429 + Retry-After
  end
```

## Design Evolution

Built in deliberate stages. Each stage is bare minimum shippable — no forward-building. Later stages swap the store, not the decision API.

### Stage 1 – In-Memory: Fixed Window + Token Bucket

Bare minimum to prove the decision function and the HTTP contract:

- Two algorithms: `fixed_window` (counter per key per tick) and `token_bucket` (refill-at-rate, burst to capacity)
- Single Go process, `sync.Mutex` + map with lazy expiry sweep
- Key = client IP only (no identity yet)
- One global policy per algorithm: fixed window takes `{ limit, window }`, token bucket takes `{ capacity, refill_per_sec }`
- Every response carries `X-RateLimit-Limit/Remaining/Reset`; denies carry `Retry-After`
- Unknown route → no limiting (middleware is opt-in per route)

```mermaid
flowchart LR
  C["Client"] --> K["Key = client IP"]
  K --> P["Policy: one algorithm"]
  P --> F["Fixed window counter"]
  P --> T["Token bucket"]
  F --> D["Allow?"]
  T --> D
  D -->|yes| H["200 + headers"]
  D -->|no| R["429 + Retry-After"]
```

Token bucket:

```mermaid
flowchart LR
  B["Bucket (capacity N)"] -->|refill rate r/s| B
  REQ["Request"] -->|takes 1 token| B
  B -->|empty| DENY["429"]
```

**Why these two first:** fixed window is the simplest correct thing (and its boundary-burst flaw is worth *seeing* before fixing); token bucket covers the burst-tolerant case your shortener's redirect path actually wants. Sliding window comes once the flaw hurts.

### Stage 2 – Policies: Sliding Window Counter, Per-Key + Per-IP

Bare minimum to handle real traffic shapes. No Redis yet — still single-instance:

- Third algorithm: `sliding_window_counter` (weighted blend of current + previous fixed window — approximate, O(1) memory per key)
- Policy model: named policies per route, each with `{ algorithm, ...params }` — `{ limit, window }` for windows, `{ capacity, refill_per_sec }` for buckets
- Key extractors: `api_key` header when present, else client IP — per-key policy wins, per-IP is the floor
- Key cardinality guard: LRU cap + TTL eviction on the in-memory map (adversarial IPs must not grow memory forever)
- Fixed-window boundary burst gets a failing test first, then the sliding counter fixes it

```mermaid
flowchart LR
  C["Client"] --> X["Key extractor"]
  X -->|api_key header| K1["Per-key policy"]
  X -->|no header| K2["Per-IP policy"]
  K1 --> S["Sliding window counter"]
  K2 --> S
  S --> D["Allow?"]
```

**Why sliding counter, not sliding log:** the log is exact but stores every timestamp — memory scales with traffic. The counter is O(1) per key and within one request of exact. At this scale, exactness isn't worth unbounded memory.

### Stage 3 – Shared State (Redis)

Bare minimum to survive two instances. The decision API doesn't change — only the store:

- Redis holds counters; all increments go through **Lua scripts** (atomic increment + TTL set in one round-trip, never check-then-set from Go)
- Token bucket in Redis: `tokens`, `last_refill` in a hash, refilled lazily inside the Lua script
- Sliding window counter in Redis: two keys (current + previous window) with TTLs
- Store outage semantics: **fail-closed by default** (deny with `429 + Retry-After`) — when Redis is unreachable we cannot know remaining quota, so we do not over-admit. Policies that prefer availability over strictness can opt into **fail-open** per policy (`SetFailOpen(true)` / `POLICY_<name>_FAIL_CLOSED=false`), which allows with log + `X-RateLimit-Fallback: true`
- Local short-circuit: tiny in-process negative cache? No — deliberate non-goal. Every decision hits Redis; added latency is measured and documented, not hand-waved

```mermaid
flowchart LR
  A["Instance A"] --> RS["Lua allow()"]
  B["Instance B"] --> RS
  RS --> R["Redis counters + TTL"]
  R -->|down| F["Fail-closed (opt-in fail-open + log)"]
```

**Why Redis, and why Lua:** two processes with local maps double-admit — shared state is the whole point. Lua because the increment-check-expire must be one atomic step; three round-trips from Go reintroduce the race the middleware exists to prevent.

### Stage 4 – Middleware + Shortener Integration + UI

Bare minimum to be *used*, not just demoed:

- Published as importable `net/http` middleware: `ratelimit.PolicyMiddlewareWithKey(set, policyName, keyFn, next)` — the shortener adds it to its redirect route in a few lines
- Policies live in config (env), not code: `POLICY_<name>_ALGO` plus `LIMIT/WINDOW` for windows or `CAPACITY/REFILL_PER_SEC` for buckets
- Demo UI (Go `html/template`, no JS): pick a policy, fire requests via form posts, watch remaining/reset update; a "burst" button that POSTs once while the *server* fans out N internal `Allow()` calls and renders all N outcomes — one POST, N decisions, no JS needed
- Deployed to Render; demo routes (`/r/{code}`, `/login`, `/api/links`) go through the middleware — shortener integration is the next separate step

```mermaid
flowchart LR
  S["Shortener"] --> M["limiter.Middleware"]
  M --> RS["Redis"]
  M -->|allow| H["302 redirect"]
  M -->|deny| R["429"]
```

### Stage 5 – Future Scaling (Design Only)

- Redis Cluster / sharding by key hash
- Local token-bucket pre-filter to cut Redis QPS, reconciled asynchronously
- Gateway-level limiting (envoy/nginx) with app-level as second layer

```mermaid
flowchart LR
  C["Clients"] --> G["Gateway limit (coarse)"]
  G --> A1["App limit (fine)"]
  G --> A2["App limit (fine)"]
  A1 --> R["Redis"]
  A2 --> R
```

## Key Design Decisions

### Algorithm Choice

| Algorithm | Memory | Exact? | Burst? | Use for |
| --------- | ------ | ------ | ------ | ------- |
| Fixed window | O(keys) | No (boundary burst) | No | Stage 1 learning, cheap global caps |
| Token bucket | O(keys) | N/A (rate, not window) | Yes (to capacity) | Shortener redirects, bursty reads |
| Sliding window counter | O(keys) | Approx (±1 req) | No | General API routes, login, write paths |

Deliberately excluded v1: sliding window log (memory scales with traffic), leaky bucket (smooths output — right for queues, wrong for admission control).

### Consistency Model

- Single-instance (stages 1–2): exact within the process, mutex-guarded
- Multi-instance (stage 3+): exact at Redis (Lua atomicity); denies while Redis is down unless a policy explicitly opts into fail-open (then at-least-once admit during the outage, flagged per-policy)

### Failure Handling

| Failure | Behavior |
| ------- | -------- |
| Limit exceeded | `429 + Retry-After: <seconds>`, counted as `rate_limited_total` |
| Redis down | Fail-closed (deny + `Retry-After`) by default; only policies that opt into fail-open allow with log + fallback header (`POLICY_<name>_FAIL_CLOSED=false`). App still starts if Redis is unreachable at boot |
| Key flood (cardinality attack) | LRU cap + TTL eviction; oldest idle keys dropped first |
| Clock skew | Stage 3+: windows derived from store time (Redis `TIME` inside Lua), never app clock. Stages 1–2 are single-process and use the wall clock — skew only matters once two instances share state |
| Duplicate counting on retry | Counting is server-side per request — client retries consume quota, by design |

## API Design

Import the library package (the demo app is not part of the importable API):

```go
import "github.com/AbePlays/go-rate-limiter-system-design/ratelimit"
```

Build a policy set and mount the middleware on the routes that need limiting:

```go
floor, err := ratelimit.NewFixedWindow(600, time.Minute) // per-IP floor
if err != nil {
	return err // wraps ratelimit.ErrInvalidConfig
}
redirects, err := ratelimit.NewTokenBucket(20, 5) // burst 20, refill 5/s
if err != nil {
	return err
}
api, err := ratelimit.NewSlidingWindow(100, time.Minute)
if err != nil {
	return err
}

set := ratelimit.NewPolicySet(floor)
set.Add("redirects", redirects)
set.Add("api", api)

// Public route: key per client IP.
mux.Handle("/r/", ratelimit.PolicyMiddlewareWithKey(set, "redirects",
	func(r *http.Request) string { return ratelimit.ClientIP(r) },
	redirectHandler))

// Authenticated route: key per account verified by your auth layer. Do not
// trust a raw client header as identity on public routes.
mux.Handle("/api/", ratelimit.PolicyMiddlewareWithKey(set, "api",
	func(r *http.Request) string { return accountID(r.Context()) },
	apiHandler))
```

`PolicyMiddleware(set, name, next)` is the shortcut that keys the named policy with `Key` (the `api_key` header when present, else client IP) and the floor with the client IP. For multi-instance shared state, construct limiters with `NewRedisFixedWindow`, `NewRedisSlidingWindow`, or `NewRedisTokenBucket` instead; they fail closed (deny) on Redis errors unless you call `SetFailOpen(true)` on that limiter. If a `PolicySet` uses a Redis-backed floor and some policies opt into fail-open, set the floor to fail-open too so it doesn't deny first; the demo does this so the per-policy flag decides, while all default policies remain fail-closed. Every constructor validates its config and returns `(*T, error)` (errors wrap `ratelimit.ErrInvalidConfig`). See `ratelimit/doc.go` for package docs and runnable examples.

HTTP contract on every limited response:

```
X-RateLimit-Limit: 100
X-RateLimit-Remaining: 42
X-RateLimit-Reset: 1718035200
```

Denied:

```
HTTP/1.1 429 Too Many Requests
Retry-After: 17
X-RateLimit-Limit: 100
X-RateLimit-Remaining: 0
X-RateLimit-Reset: 1718035200
```

Demo endpoints:

```
GET  /                  -> demo UI (form posts simulated decisions)
GET  /about             -> project overview
GET  /r/{code}          -> redirect route, policy "redirects" keyed by client IP
POST /login             -> login route, policy "login" keyed by client IP
POST /api/links         -> API route, policy "api" keyed by Authorization: Bearer token (else IP)
GET  /healthz           -> JSON liveness/backend status (200 even when Redis is down, status "degraded")
GET  /metrics           -> counters: rate_limited_total, fallback_allow_total
```

The three middleware routes set the headers/429 contract above. `/r/{code}`, `/login`, and `/api/links` are demo routes, not the real shortener (integration comes next). `/metrics` counts middleware decisions on those routes; the UI form's simulated calls bypass the middleware and are not counted.

## Frontend

Server-rendered with Go's `html/template`, no JavaScript — same constraint as the shortener and worker pool:

- `GET /` — policy picker (dropdown), key input, "send request" + "burst ×20" buttons (plain form posts)
- Response panel showing allow/deny, remaining, and reset time
- `GET /about` — project overview, same voice as the other two

## Implementation Status

| Stage | Status |
| ----- | ------ |
| In-memory fixed window + token bucket | Done |
| Sliding window counter + per-key/per-IP policies | Done |
| Redis shared state + fail-closed default + opt-in fail-open | Done |
| Middleware + demo UI + env-driven policies + `/metrics` + `/healthz` | Done |
| URL shortener integration | Next (separate repo) |
| Cluster / gateway layering | Designed only |
| Auth / billing quotas | Future project |

## Tech Stack

- **Language:** Go
- **Store:** in-memory (stages 1–2) → Redis, Upstash in production (stage 3+)
- **Frontend:** Go `html/template`, no JavaScript
- **Containerization:** Docker + Docker Compose
- **CI/CD:** GitHub Actions (format, vet, `go test -race` against real Redis service container, build)
- **Hosting:** Render

## Getting Started

```bash
git clone <repo-url>
cd go-rate-limiter-system-design
make compose-up
```

The app is available at `http://localhost:8080`.

### Configuration

| Variable | Default | Meaning |
| -------- | ------- | ------- |
| `TRUSTED_PROXY_HOPS` | `0` | Number of trusted reverse proxies in front of the app. `0` ignores `X-Forwarded-For` entirely and keys every request by its TCP peer. Set `1` behind a single proxy (e.g. Render's router) so the client IP is read from the right-hand end of the header. Never set it higher than the number of proxies you control: entries further left are client-forged. |
| `REDIS_URL` | unset | Redis connection URL (e.g. `redis://redis:6379`). Unset uses in-memory limiters; `docker compose` sets it for the app. If Redis is unreachable at startup the app logs a warning, starts anyway, and falls back per policy. |
| `PORT` | `8080` | HTTP listen port. |
| `POLICY_<name>_ALGO` | per policy | Policy algorithm: `fixed_window`, `sliding_window`, or `token_bucket`. Setting this for an unknown name creates a custom policy; its params are then required. Defaults: `redirects` token bucket, `login` sliding window, `api` sliding window. |
| `POLICY_<name>_LIMIT` | default | Window policies only: requests allowed per window (`>= 1`). |
| `POLICY_<name>_WINDOW` | default | Window policies only: Go duration (`1m`, `30s`) or whole seconds (`60`), at least `1s`. |
| `POLICY_<name>_CAPACITY` | default | Bucket policies only: burst capacity (`>= 1`). |
| `POLICY_<name>_REFILL_PER_SEC` | default | Bucket policies only: tokens refilled per second (`> 0`). |
| `POLICY_<name>_FAIL_CLOSED` | `true` | Redis policies only: default `true` denies requests (`429 + Retry-After`) when Redis errors; set `false` to opt into fail-open (allow + log + `X-RateLimit-Fallback: true`). |

Default policies: `redirects` token bucket capacity 20 refill 5/s; `login` sliding window 5/min; `api` sliding window 100/min. Every policy also sits behind the 600/min per-IP floor. Example overrides: `POLICY_LOGIN_LIMIT=3 POLICY_LOGIN_WINDOW=30s POLICY_REDIRECTS_FAIL_CLOSED=false`.

See the `Makefile` for the full set of available commands (tests, formatting, linting, Docker).

## License

MIT
