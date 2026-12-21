// Package doctor checks each configured provider key with one cheap request
// to the provider's model list, and reports what it found. Keys are sent only
// to their own provider, and only their environment variable name is printed.
package doctor

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kaiser-data/free-llm-proxy-router/pkg/config"
)

// Result is the outcome of checking one key (or one keyless provider).
type Result struct {
	Provider string
	Key      string // environment variable name, "-" for keyless providers
	Status   string // ok, rejected, rate_limited, unreachable, no_key, http_<code>, no_models_endpoint
	Detail   string
}

// Check runs the probes for every enabled provider. Disabled providers are skipped.
func Check(ctx context.Context, client *http.Client, providers []config.ProviderConfig) []Result {
	// Keys must never follow a redirect to another host, whatever client the
	// caller passed in. A 3xx is reported as its own status instead.
	safe := *client
	safe.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client = &safe
	var out []Result
	for _, p := range providers {
		if !p.Enabled {
			continue
		}
		if p.APIKeyEnv == "" && p.APIKey == "" {
			out = append(out, probe(ctx, client, p, "-"))
			continue
		}
		keys := p.KeyEnvironment()
		if len(keys) == 0 {
			out = append(out, Result{Provider: p.ID, Key: p.APIKeyEnv, Status: "no_key", Detail: "variable not set"})
			continue
		}
		for _, k := range keys {
			single := p
			single.APIKey = k.Value
			single.APIKeyEnv = ""
			out = append(out, probe(ctx, client, single, k.Name))
		}
	}
	return out
}

func probe(ctx context.Context, client *http.Client, p config.ProviderConfig, keyName string) Result {
	res := Result{Provider: p.ID, Key: keyName}
	endpoint := strings.TrimRight(p.BaseURL, "/") + "/models"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		res.Status, res.Detail = "unreachable", "bad base_url"
		return res
	}
	if h, v := p.ResolvedAuth(); v != "" && v != "Bearer " {
		req.Header.Set(h, v)
	}
	for k, v := range p.ExtraHeaders {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		res.Status, res.Detail = "unreachable", describeNetErr(err)
		return res
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))

	switch code := resp.StatusCode; {
	case code >= 200 && code < 300:
		res.Status = "ok"
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		res.Status = "rejected"
		res.Detail = fmt.Sprintf("HTTP %d", code)
	case code == http.StatusTooManyRequests:
		res.Status = "rate_limited"
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			res.Detail = "retry after " + ra + "s"
		}
	case code >= 300 && code < 400:
		res.Status = "redirect"
		res.Detail = "not followed; check base_url"
	case code == http.StatusNotFound:
		res.Status = "no_models_endpoint"
		res.Detail = "provider has no /models; key not verified"
	default:
		res.Status = "http_" + strconv.Itoa(code)
	}
	return res
}

// describeNetErr keeps the reason and drops the URL, which can be long.
func describeNetErr(err error) string {
	if ue, ok := err.(interface{ Unwrap() error }); ok && ue.Unwrap() != nil {
		err = ue.Unwrap()
	}
	s := err.Error()
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

// Timeout is the per-probe limit used by the command.
const Timeout = 10 * time.Second
