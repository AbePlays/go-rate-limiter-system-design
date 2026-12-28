package ratelimit

import (
	"net/http"
	"strings"
)

// Key returns the policy key for r: the api_key header when present, else
// ClientIP. identified reports whether the key came from the header. The header
// is client-supplied and unverified; prefer PolicyMiddlewareWithKey with an
// identity resolved by your own auth layer, and use Key only when a raw header
// key is acceptable (e.g. anonymous per-key demo testing).
func Key(r *http.Request) (key string, identified bool) {
	apiKey := strings.TrimSpace(r.Header.Get("api_key"))
	if apiKey != "" {
		return apiKey, true
	}

	return ClientIP(r), false
}
