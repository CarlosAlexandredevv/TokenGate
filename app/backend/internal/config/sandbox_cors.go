package config

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	defaultSandboxEnabled            = false
	defaultSandboxRateLimitIPRPM     = 20
	defaultSandboxRateLimitGlobalRPM = 120
	maxSandboxRateLimitRPM           = 100000
	defaultSandboxMaxInjectedLatency = 2 * time.Second
	maxAllowedSandboxInjectedLatency = 5 * time.Second
)

func parseCORSAllowedOrigins(lookup func(string) (string, bool)) ([]string, error) {
	raw, ok := lookup("CORS_ALLOWED_ORIGINS")
	if !ok || strings.TrimSpace(raw) == "" {
		return nil, nil
	}

	parts := strings.Split(raw, ",")
	origins := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		origin := strings.TrimSpace(part)
		if origin == "" {
			return nil, fmt.Errorf("invalid CORS_ALLOWED_ORIGINS %q: contains empty origin entry", raw)
		}
		if origin != "*" {
			parsed, err := url.Parse(origin)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
				return nil, fmt.Errorf("invalid CORS_ALLOWED_ORIGINS entry %q: must be '*' or scheme://host[:port]", origin)
			}
			origin = parsed.Scheme + "://" + parsed.Host
		}
		if _, dup := seen[origin]; dup {
			continue
		}
		seen[origin] = struct{}{}
		origins = append(origins, origin)
	}
	return origins, nil
}

func parseSandboxMaxInjectedLatency(lookup func(string) (string, bool)) (time.Duration, error) {
	d, err := parseDuration(lookup, "SANDBOX_MAX_INJECTED_LATENCY", defaultSandboxMaxInjectedLatency, true)
	if err != nil {
		return 0, err
	}
	if d > maxAllowedSandboxInjectedLatency {
		return 0, fmt.Errorf("invalid SANDBOX_MAX_INJECTED_LATENCY %q: must not exceed %s", d.String(), maxAllowedSandboxInjectedLatency.String())
	}
	return d, nil
}
