package proxy

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/kaiser-data/free-llm-proxy-router/pkg/config"
	"github.com/kaiser-data/free-llm-proxy-router/pkg/metrics"
)

// outcome says what one attempt on a provider/model means for the chain.
type outcome int

type attemptResult struct {
	resp        *Response
	outcome     outcome
	calls       int   // upstream calls made (counted against max_attempts)
	err         error // set only when ctx ended; the chain must stop
	upstreamErr error // transport error when ctx did not end (used by strict_agents)
}

// cooldownKey is the rate-limit cooldown key for one model on one key slot.
// With a single key it is "provider/model", so a model-wide cooldown (404)
// and a 429 share the key.
func cooldownKey(providerID, modelID string, slot, numKeys int) string {
	if numKeys <= 1 {
		return providerID + "/" + modelID
	}
	return fmt.Sprintf("%s/%s#%d", providerID, modelID, slot+1)
}

// attempt is the single path every upstream chat call goes through — the
// strategy chain, OpenRouter's models[] call and the direct-model route:
// admit (cooldowns, local quotas, spacing) → reserve → call → record outcome.
//
// A 429 cools down only the key slot that hit it, so the same model is tried
// again right away on the next free key slot.
func (fc *FallbackChain) attempt(ctx context.Context, providerID, modelID string, body map[string]any, estTokens int) attemptResult {
	providerCfg := fc.findProvider(providerID)
	if providerCfg == nil {
		return attemptResult{outcome: outSkipProvider}
	}
	if !fc.Cfg.Proxy.StrictAgents {
		if fc.RateLimiter.IsOnCooldown(providerID) {
			log.Printf("fallback: %s on cooldown — skipping provider", providerID)
			metrics.Default.Inc("router_skips_total", "provider", providerID, "scope", "provider")
			return attemptResult{outcome: outSkipProvider}
		}
		if fc.RateLimiter.IsOnCooldown(providerID + "/" + modelID) {
			log.Printf("fallback: %s/%s on cooldown — skipping model", providerID, modelID)
			metrics.Default.Inc("router_skips_total", "provider", providerID, "scope", "model")
			return attemptResult{outcome: outSkipModel}
		}
	}

	keys := providerCfg.AllKeys()
	numSlots := len(keys)
	if numSlots == 0 {
		numSlots = 1 // keyless provider (local Ollama) or no key configured
	}
	calls := 0
	var last attemptResult
	triedSlot := false
	for i := 0; i < numSlots; i++ {
		slot := i // fill keys in order; a slot on cooldown is skipped without a call
		if fc.RateLimiter.IsOnCooldown(cooldownKey(providerID, modelID, slot, len(keys))) ||
			fc.RateLimiter.IsOnCooldown(authCooldownKey(providerID, slot, len(keys))) {
			continue
		}
		triedSlot = true
		callCfg := *providerCfg
		if len(keys) > 0 {
			// Always send the chosen key, so a config with only KEY_2 set works.
			callCfg.APIKey = keys[slot]
			callCfg.APIKeyEnv = ""
		}
		res := fc.callOnce(ctx, callCfg, providerID, modelID, body, estTokens)
		observeUpstream(providerID, res)
		calls += res.calls
		res.calls = calls
		if isKeyRejection(res.resp) {
			// A rejected key says nothing about the provider's other keys:
			// cool down this key for every model and try the next one.
			fc.RateLimiter.SetCooldown(authCooldownKey(providerID, slot, len(keys)), time.Now().Add(authCooldown))
			log.Printf("fallback: %s auth error %d on key slot %d — key cooldown %s", providerID, res.resp.StatusCode, slot+1, authCooldown)
			last = res
			continue
		}
		if res.outcome != outModelFail || res.resp == nil || res.resp.StatusCode != http.StatusTooManyRequests {
			return res
		}
		// 429: cool down this key slot only and try the next one.
		fc.cooldown429(providerID, modelID, slot, len(keys), res.resp)
		if len(keys) > 1 {
			log.Printf("fallback: %s/%s rate limited on key slot %d — trying next key", providerID, modelID, slot+1)
		}
		last = res
	}
	if !triedSlot {
		if fc.allKeysRejected(providerID, numSlots, len(keys)) {
			return attemptResult{outcome: outSkipProvider}
		}
		log.Printf("fallback: %s/%s rate limited on every key — skipping model", providerID, modelID)
		return attemptResult{outcome: outSkipModel}
	}
	return last
}

// observeUpstream records one upstream call in the metrics registry. Only the
// provider, the outcome and the HTTP status are recorded: never the model, the
// key or any part of the request or answer.
func observeUpstream(providerID string, res attemptResult) {
	status := "none"
	if res.resp != nil && res.resp.StatusCode != 0 {
		status = strconv.Itoa(res.resp.StatusCode)
	}
	metrics.Default.Inc("router_upstream_calls_total",
		"provider", providerID, "outcome", res.outcome.String(), "status", status)
}

// String names an outcome for metrics labels.
func (o outcome) String() string {
	switch o {
	case outSkipModel:
		return "skip_model"
	case outSkipProvider:
		return "skip_provider"
	case outSuccess:
		return "success"
	case outEmpty:
		return "empty"
	case outModelFail:
		return "model_fail"
	case outProviderFail:
		return "provider_fail"
	}
	return "unknown"
}

// allKeysRejected reports whether every key slot of a provider is cooling down
// after a 401/403, so the provider can be skipped without walking its models.
func (fc *FallbackChain) allKeysRejected(providerID string, numSlots, numKeys int) bool {
	for slot := 0; slot < numSlots; slot++ {
		if !fc.RateLimiter.IsOnCooldown(authCooldownKey(providerID, slot, numKeys)) {
			return false
		}
	}
	return true
}

// authCooldownKey is the cooldown key for a key slot whose key was rejected
// (401/403). It spans all models. With a single key it is the provider itself,
// so a provider whose only key is bad sits out entirely.
func authCooldownKey(providerID string, slot, numKeys int) string {
	if numKeys <= 1 {
		return providerID
	}
	return fmt.Sprintf("%s#key%d", providerID, slot+1)
}

// cooldown429 puts a model's key slot on cooldown after a 429, or a wider
// scope when the provider's quirks say the quota is wider (see
// rateLimitScope).
func (fc *FallbackChain) cooldown429(providerID, modelID string, slot, numKeys int, resp *Response) {
	waitDur, scope := quirksFor(providerID).rateLimitCooldown(providerID, resp)
	until := time.Now().Add(waitDur)
	switch scope {
	case scopeProvider:
		fc.RateLimiter.SetCooldown(providerID, until)
		log.Printf("fallback: %s rate limited on every key — provider cooldown %s", providerID, waitDur.Round(time.Second))
	case scopeKeySlotAllModels:
		fc.RateLimiter.SetCooldown(cooldownKey(providerID, modelID, slot, numKeys), until)
		n := 1
		if fc.Catalog != nil {
			for _, e := range fc.Catalog.ByProvider(providerID) {
				if e.ModelID != modelID {
					fc.RateLimiter.SetCooldown(cooldownKey(providerID, e.ModelID, slot, numKeys), until)
					n++
				}
			}
		}
		log.Printf("fallback: %s quota spent on key slot %d — cooling %d models for %s", providerID, slot+1, n, waitDur.Round(time.Second))
	default:
		key := cooldownKey(providerID, modelID, slot, numKeys)
		fc.RateLimiter.SetCooldown(key, until)
		log.Printf("fallback: %s rate limited — cooldown %s", key, waitDur.Round(time.Second))
	}
}

// callOnce makes one upstream call with a fixed key and classifies it.
// Provider-specific steps come from quirksFor; the failure handling from
// classifyFailure.
func (fc *FallbackChain) callOnce(ctx context.Context, callCfg config.ProviderConfig, providerID, modelID string, body map[string]any, estTokens int) attemptResult {
	q := quirksFor(providerID)
	keepReservation := false
	if q.admit != nil {
		release, skip := q.admit(ctx, fc.quirkEnv(), modelID, estTokens)
		if skip != nil {
			return *skip
		}
		if release != nil {
			defer func() {
				if !keepReservation {
					release()
				}
			}()
		}
	}

	resp, err := fc.callProvider(ctx, callCfg, body)
	calls := 1
	if err == nil && q.retryWait != nil {
		if wait := q.retryWait(resp); wait > 0 {
			log.Printf("fallback: %s/%s not ready, retrying in %s", providerID, modelID, wait)
			if serr := sleepCtx(ctx, wait); serr != nil {
				return attemptResult{calls: calls, err: serr}
			}
			resp, err = fc.callProvider(ctx, callCfg, body)
			calls++
		}
	}
	if ctx.Err() != nil {
		// Deadline or client went away; not the provider's fault.
		resp.Close()
		return attemptResult{calls: calls, err: ctx.Err()}
	}

	if err == nil && resp.StatusCode == http.StatusOK {
		keepReservation = true
		// Counted per model per day; this is what usage.json persists.
		fc.RateLimiter.Provider(providerID).RecordRequest(q.usageModelFor(modelID, resp))
		if q.onSuccess != nil {
			q.onSuccess(fc.quirkEnv(), resp)
		}
		if resp.isEmpty() {
			// Reasoning models (gpt-oss) can spend a small max_tokens budget on
			// hidden reasoning, and some free endpoints return 200 with nothing
			// in it. Neither is an answer: try another model.
			log.Printf("fallback: %s/%s returned an empty completion — trying next model", providerID, modelID)
			return attemptResult{resp: resp, outcome: outEmpty, calls: calls}
		}
		fc.ReliabilityTracker.Record(providerID, true)
		return attemptResult{resp: resp, outcome: outSuccess, calls: calls}
	}

	v := classifyFailure(resp)
	if !fc.Cfg.Proxy.StrictAgents {
		if v.modelCooldown > 0 {
			fc.RateLimiter.SetCooldown(providerID+"/"+modelID, time.Now().Add(v.modelCooldown))
		}
		if v.countFailure {
			fc.ReliabilityTracker.Record(providerID, false)
			if v.coolIfUnreliable && fc.ReliabilityTracker.ShouldCooldown(providerID) {
				fc.RateLimiter.SetCooldown(providerID, time.Now().Add(unreliableProviderCooldown))
				log.Printf("fallback: %s reliability below 50%% — short cooldown", providerID)
			}
		}
	}
	fc.ErrorLog.record(providerID, modelID, resp, err, v.reason)
	if resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		// A 429 is logged by cooldown429 once its cooldown is known.
		log.Printf("fallback: %s/%s %s%s", providerID, modelID, v.reason, upstreamErrSnippet(resp, err))
	}
	return attemptResult{resp: resp, outcome: v.outcome, calls: calls, upstreamErr: err}
}

// sleepCtx waits for d or until ctx ends, whichever comes first.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
