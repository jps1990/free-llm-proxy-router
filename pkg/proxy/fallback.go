package proxy

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/kaiser-data/free-llm-proxy-router/pkg/catalog"
	"github.com/kaiser-data/free-llm-proxy-router/pkg/config"
	"github.com/kaiser-data/free-llm-proxy-router/pkg/ratelimit"
	"github.com/kaiser-data/free-llm-proxy-router/pkg/reliability"
	"github.com/kaiser-data/free-llm-proxy-router/pkg/strategy"
)

// FallbackChain manages the ordered provider fallback logic.
//
// Fallback order:
//  1. OpenRouter with models[] array (native intra-provider fallback)
//  2. Groq (service_tier only if configured; free orgs reject "auto")
//  3. Gemini (4-dimensional rate limit check)
//  4. Remaining providers (sorted by strategy)
//  5. OpenRouter with model: "openrouter/free" (ultimate fallback)
//
// Special cases:
//   - HuggingFace 503+loading: wait estimated_time, retry SAME provider
//   - Cerebras: pre-emptive slowdown if remaining-requests < 2
type FallbackChain struct {
	Cfg      *config.Config
	Strategy strategy.Strategy
	Catalog  *catalog.Catalog
	// Free is Catalog.FreeEntries() computed once per catalog load and shared
	// by every request; it must not be modified. Nil computes it per call.
	Free               []catalog.CatalogEntry
	RateLimiter        *ratelimit.GlobalTracker
	GeminiTracker      *ratelimit.GeminiTracker
	ReliabilityTracker *reliability.Tracker
	HTTPClient         *http.Client
	// Filters drop candidates that cannot serve the request (proxy.filters),
	// built once per config load. Nil filters nothing.
	Filters strategy.Filters
	// Stream asks providers for SSE. A provider's stream is committed to the
	// client at its first content chunk; everything before that still falls
	// back. Gemini is always buffered (its thoughts are stripped from the
	// full body).
	Stream bool
	// Signatures caches Gemini thought signatures across requests; see
	// gemini_signatures.go. Shared from the Server, never per-request.
	Signatures *thoughtSignatureCache
	// ErrorLog records failed upstream calls (proxy.error_log). Nil is off.
	ErrorLog *errorLog
}

// Request is the parsed incoming chat-completions request.
type Request struct {
	Model     string           `json:"model"`
	Messages  []map[string]any `json:"messages"`
	Stream    bool             `json:"stream,omitempty"`
	MaxTokens int              `json:"max_tokens,omitempty"`
	// Raw holds the original request body for passthrough.
	Raw map[string]any `json:"-"`
}

// Response wraps an upstream HTTP response.
type Response struct {
	StatusCode int
	Header     http.Header
	Body       []byte
	// UsedModel is the model that actually served the request (from response body).
	UsedModel string
	// Truncated marks an empty finish_reason=length reply returned only because
	// nothing better answered; it must not be cached.
	Truncated bool

	// stream is set when the provider answered with SSE and content is
	// flowing; Body is then unused and the caller must write or Close it.
	stream *upstreamStream
	// emptyStream: the provider's stream ended without any content.
	emptyStream bool
	// bodyChecked/emptyBody: callProvider already parsed a buffered 200
	// body (once, for both UsedModel and emptiness).
	bodyChecked, emptyBody bool
}

// isEmpty reports whether a 200 carries no usable completion.
func (r *Response) isEmpty() bool {
	switch {
	case r.emptyStream:
		return true
	case r.stream != nil:
		return false
	case r.bodyChecked:
		return r.emptyBody
	}
	return isEmptyCompletion(r.Body)
}

// Close releases a committed upstream stream, if any.
func (r *Response) Close() {
	if r != nil && r.stream != nil {
		r.stream.Close()
	}
}

// withRequestTimeout applies fallback.request_timeout to ctx.
func (fc *FallbackChain) withRequestTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if d := fc.Cfg.Fallback.RequestTimeout; d > 0 {
		return context.WithTimeout(ctx, d)
	}
	return context.WithCancel(ctx)
}

// Execute runs the fallback chain for the given request.
// Returns the first successful response or an error if all providers fail.
func (fc *FallbackChain) Execute(ctx context.Context, req Request) (*Response, error) {
	ctx, cancel := fc.withRequestTimeout(ctx)
	resp, err := fc.execute(ctx, req)
	if resp != nil && resp.stream != nil {
		// The request deadline keeps bounding the stream; it ends with it.
		resp.stream.onClose(cancel)
	} else {
		cancel()
	}
	return resp, err
}

func (fc *FallbackChain) execute(ctx context.Context, req Request) (*Response, error) {
	freeEntries := fc.Free
	if freeEntries == nil {
		freeEntries = fc.Catalog.FreeEntries()
	}
	stratReq := strategy.Request{
		Messages:              req.Messages,
		EstimatedPromptTokens: estimateTokens(req.Messages),
		MaxTokens:             req.MaxTokens,
		Stream:                req.Stream,
		Model:                 req.Model,
		HasTools:              hasTools(req.Raw),
	}
	est := stratReq.EstimatedPromptTokens

	// Filters drop models that cannot serve the request before ranking. If
	// none is left, only the openrouter/free router below can still answer.
	candidates := fc.Filters.Apply(stratReq, freeEntries)
	filteredOut := len(candidates) == 0 && len(freeEntries) > 0
	if filteredOut {
		log.Printf("fallback: filters %v left no candidate model", fc.Filters.Names())
	}

	ranked := capCandidates(fc.Strategy.Rank(stratReq, candidates, nil), fc.Cfg.Fallback.MaxCandidates)
	maxAttempts := fc.Cfg.Fallback.MaxAttempts
	if maxAttempts < 0 {
		maxAttempts = 5
	}
	// maxAttempts == 0 means infinite (no limit)

	// Try one model per provider in ranked order.
	//
	// Key invariant: once a provider fails at provider level, ALL remaining
	// entries for it are skipped, and model-level failures are capped at
	// fallback.max_models_per_provider (default 3; 0 or negative walks every
	// ranked model). The cap keeps a large provider (NVIDIA NIM, 70+ models)
	// from using up maxAttempts before Groq, Cerebras or Gemini.
	//
	// OpenRouter is called once, with all its ranked models in a models[]
	// array (native fallback), at the position of its best-ranked entry, so a
	// strategy that ranks Groq or Cerebras first gets them first.
	maxPerProvider := fc.Cfg.Fallback.MaxModelsPerProvider
	if maxPerProvider <= 0 {
		maxPerProvider = len(ranked) + 1 // unlimited: walk every ranked model
	}
	attempts := 0
	openRouterTried := false
	failedProviders := make(map[string]bool)
	providerTries := make(map[string]int)
	var lastTruncated *Response // empty finish_reason=length reply, used only if nothing better answers
	// If every upstream call rejected the request itself (400/413/422), the
	// client gets that rejection, not a retryable 503: retrying cannot help.
	//
	// Only when that is certain: a provider skipped for cooldown or quota
	// might have accepted the request, so then one provider's 400 (its own
	// quirk) stays a 503 unless a second provider rejected the request too.
	var lastRejection *Response
	otherFailures, skipped := false, false
	rejectedBy := map[string]bool{}
	noteFailure := func(providerID string, res attemptResult) {
		if res.calls == 0 {
			skipped = true // cooldown, local quota, every key rejected
			return
		}
		if isRequestRejection(res.resp) {
			lastRejection = res.resp
			rejectedBy[providerID] = true
		} else {
			otherFailures = true
		}
	}
	for _, r := range ranked {
		if maxAttempts > 0 && attempts >= maxAttempts {
			break
		}
		if failedProviders[r.ProviderID] {
			continue
		}
		modelID := r.ModelID
		body := (map[string]any)(nil)
		if r.ProviderID == "openrouter" {
			if openRouterTried {
				continue
			}
			openRouterTried = true
			orModels := fc.availableModels("openrouter", ranked)
			if len(orModels) == 0 {
				continue
			}
			// Provider: OpenRouter
			// The free tier accepts at most 3 items in the models[] array
			// (400 "'models' array must have 3 items or fewer").
			// Last verified: 2026-11-20
			if len(orModels) > openRouterModelsArrayLimit {
				orModels = orModels[:openRouterModelsArrayLimit]
			}
			modelID = orModels[0]
			body = fc.buildBody("openrouter", req.Raw, modelID)
			body["models"] = orModels
		} else {
			body = fc.buildBody(r.ProviderID, req.Raw, modelID)
		}

		res := fc.attempt(ctx, r.ProviderID, modelID, body, est)
		attempts += res.calls
		if res.err != nil {
			return nil, res.err // request deadline or client gone
		}
		if res.outcome != outSuccess {
			noteFailure(r.ProviderID, res)
		}
		switch res.outcome {
		case outSuccess:
			return res.resp, nil
		case outSkipModel:
			continue
		case outSkipProvider, outProviderFail:
			failedProviders[r.ProviderID] = true
			continue
		case outEmpty:
			if isEmptyTruncated(res.resp.Body) {
				lastTruncated = res.resp
			}
		}
		// outModelFail / outEmpty: the provider is fine, try its next model.
		providerTries[r.ProviderID]++
		if r.ProviderID == "openrouter" || providerTries[r.ProviderID] >= maxPerProvider {
			failedProviders[r.ProviderID] = true
		}
	}

	// Ultimate fallback: OpenRouter's free router picks any free model. It
	// runs even after maxAttempts, as the one designed last resort.
	//
	// The filters judge it like any model. It has no context window or
	// supported_parameters, so it runs only where the filters keep unknowns.
	if fc.findProvider("openrouter") != nil && !failedProviders["openrouter"] &&
		fc.Filters.Keeps(stratReq, openRouterFreeEntry) {
		log.Printf("fallback: trying openrouter/free ultimate fallback")
		body := OpenRouterFreeRouterRequest(fc.buildBody("openrouter", req.Raw, "openrouter/free"))
		if stratReq.HasTools && len(fc.Filters) > 0 {
			requireParameters(body)
		}
		res := fc.attempt(ctx, "openrouter", "openrouter/free", body, est)
		attempts += res.calls
		if res.err != nil {
			return nil, res.err
		}
		if res.outcome == outSuccess {
			return res.resp, nil
		}
		noteFailure("openrouter", res)
	}

	if lastTruncated != nil {
		lastTruncated.Truncated = true
		return lastTruncated, nil
	}
	if lastRejection != nil && !otherFailures && (!skipped || len(rejectedBy) >= 2) {
		return lastRejection, nil
	}
	if filteredOut {
		return nil, fmt.Errorf("%w (filters: %v)", strategy.ErrNoCandidates, fc.Filters.Names())
	}
	if fc.Cfg.Fallback.MaxAttempts == 0 {
		return nil, fmt.Errorf("all providers exhausted (unlimited attempts)")
	}
	return nil, fmt.Errorf("all providers exhausted after %d attempts", attempts)
}

// capCandidates keeps the first n ranked entries. n <= 0 keeps them all.
func capCandidates(ranked []strategy.RankedEntry, n int) []strategy.RankedEntry {
	if n <= 0 || len(ranked) <= n {
		return ranked
	}
	return ranked[:n]
}

// openRouterFreeEntry stands for the openrouter/free router when the filters
// judge it: it picks the model itself, so nothing about it is known.
var openRouterFreeEntry = catalog.CatalogEntry{ProviderID: "openrouter", ModelID: "openrouter/free", IsFree: true}

// availableModels returns a provider's ranked models that are not on cooldown.
func (fc *FallbackChain) availableModels(providerID string, ranked []strategy.RankedEntry) []string {
	var out []string
	for _, m := range fc.collectProviderModels(providerID, ranked) {
		if !fc.RateLimiter.IsOnCooldown(providerID + "/" + m) {
			out = append(out, m)
		}
	}
	return out
}

const (
	outSkipModel    outcome = iota // not called: this model is unavailable (cooldown, local quota)
	outSkipProvider                // not called: the whole provider is unavailable
	outSuccess                     // a usable completion
	outEmpty                       // 200 without content: try another model
	outModelFail                   // this model failed; the provider's other models may answer
	outProviderFail                // the provider rejects this request or is unusable: skip it
)

func (fc *FallbackChain) findProvider(id string) *config.ProviderConfig {
	return findProviderCfg(fc.Cfg, id)
}

func (fc *FallbackChain) collectProviderModels(providerID string, ranked []strategy.RankedEntry) []string {
	var models []string
	for _, r := range ranked {
		if r.ProviderID == providerID {
			models = append(models, r.ModelID)
		}
	}
	return models
}

const (
	// openRouterModelsArrayLimit caps the native-fallback models[] array:
	// the OpenRouter free tier rejects more with 400 ("'models' array must
	// have 3 items or fewer"). Verified 2026-11-20.
	openRouterModelsArrayLimit = 3
	// transportModelCooldown cools a model whose request failed at the
	// transport level (timeout, conn refused) so one hung model costs its
	// timeout once per window instead of stalling every walk.
	transportModelCooldown = 5 * time.Minute
	// min429Cooldown floors the 429 cooldown when the provider sent no
	// retry hint (no Retry-After, no reset header) and the chain had to
	// guess. The guess is 5s, so a model that had just spent its per-minute
	// window was retried within the same minute and burned more attempts.
	// 30s matches the RPM-window semantics. An explicit provider hint is
	// always honored as-is, so a per-second tier still waits only 1-2s.
	min429Cooldown = 30 * time.Second
	// zeroQuotaCooldown applies when a 429 reports a quota "limit: 0": the
	// model is listed but not on the free tier, so retrying soon is pointless.
	zeroQuotaCooldown = 24 * time.Hour
	// missingModelCooldown applies when a provider returns 404 for a model.
	missingModelCooldown = time.Hour
	// badRequestCooldown applies to a model whose 400 names the model itself
	// (see isModelSpecific400).
	badRequestCooldown = time.Hour
	// authCooldown applies to a key slot (or a single-key provider) after 401/403.
	authCooldown = 10 * time.Minute
	// consentCooldown applies to a model whose upstream provider awaits the
	// account's consent (Provider: UnoRouter, 403 consent_required). Consent
	// is given by a human on the provider's site, so retrying sooner than an
	// hour cannot succeed; the model stays cataloged for after consenting.
	consentCooldown = time.Hour
	// serverErrorCooldown applies to a model after a 5xx.
	serverErrorCooldown = 30 * time.Second
)
