package proxy

import (
	"log"
)

// requireParameters asks OpenRouter to route only to providers that support
// every request parameter, so a tool request is not silently answered by a
// provider that ignores the tools.
func requireParameters(body map[string]any) {
	prov, _ := body["provider"].(map[string]any)
	prov = copyMap(prov) // the client's own provider object stays untouched
	prov["require_parameters"] = true
	body["provider"] = prov
}

// anthropicOnlyFields are request fields specific to the Anthropic Messages API
// that are not part of the OpenAI spec and will cause 400 errors on other providers.
var anthropicOnlyFields = []string{
	"promptcachekey",
	"prompt_cache_key",
	"thinking",
	"betas",
}

// groqRejectedAssistantFields are fields that reasoning models on other
// providers return on assistant messages and clients replay, but that Groq
// rejects with a 400 ("property 'reasoning_content' is unsupported",
// verified 2026-12-12). Groq accepts "reasoning", so that one stays.
var groqRejectedAssistantFields = []string{
	"reasoning_content",
	"reasoning_details",
	"annotations",
}

// stripAssistantFields deletes fields from every assistant message in
// place. Callers pass buildBody's private copy of the messages.
func stripAssistantFields(body map[string]any, fields []string) {
	msgs, _ := body["messages"].([]any)
	for _, m := range msgs {
		msg, ok := m.(map[string]any)
		if !ok || msg["role"] != "assistant" {
			continue
		}
		for _, f := range fields {
			delete(msg, f)
		}
	}
}

func (fc *FallbackChain) buildBody(providerID string, raw map[string]any, modelID string) map[string]any {
	body := copyMap(raw)
	// copyMap is shallow: body["messages"] would still alias the client's
	// parsed request, and every provider attempt builds from the same raw.
	// Without a private copy, a transform that writes into a message (a
	// tool-call rewrite for one provider's quirk, say) leaks into the next
	// provider's attempt and mutates the caller's request in place.
	if msgs, ok := body["messages"].([]any); ok {
		body["messages"] = deepCopySlice(msgs)
	}
	body["model"] = modelID
	if fc.Stream && (providerID != "gemini" || (fc.Cfg != nil && fc.Cfg.Fallback.GeminiStream)) {
		body["stream"] = true
	} else {
		// Buffered: the chain parses the JSON answer. stream_options is only
		// valid with stream:true and strict backends reject it otherwise.
		delete(body, "stream")
		delete(body, "stream_options")
	}

	// Strip Anthropic-specific fields that other providers reject with 400.
	for _, f := range anthropicOnlyFields {
		delete(body, f)
	}

	normalizeMaxTokens(body)

	// Apply max_tokens_cap from strategy_overrides if the strategy has one configured
	// and the client hasn't already requested fewer tokens.
	if fc.Strategy != nil {
		if overrides, ok := fc.Cfg.Proxy.StrategyOverrides[fc.Strategy.Name()]; ok {
			if capRaw, ok := overrides["max_tokens_cap"]; ok {
				cap, _ := toInt(capRaw)
				if cap > 0 {
					current, _ := toInt(body["max_tokens"])
					if current == 0 || current > cap {
						body["max_tokens"] = cap
					}
				}
			}
		}
	}

	// Provider-native service tier (e.g. Groq), only when explicitly configured:
	// Groq rejects service_tier "auto" for free-tier orgs with a 400.
	if pc := fc.findProvider(providerID); pc != nil && pc.NativeFeatures.ServiceTier != "" {
		body["service_tier"] = pc.NativeFeatures.ServiceTier
	}

	if providerID == "groq" {
		stripAssistantFields(body, groqRejectedAssistantFields)
	}

	// Gemini 3.x rejects replayed tool-call history that lacks thought
	// signatures (opencode and other OpenAI clients strip them). Re-inject
	// what earlier Gemini responses carried; see gemini_signatures.go.
	if providerID == "gemini" {
		fromCache, sentinel := injectGeminiThoughtSignatures(body, fc.Signatures)
		if fromCache+sentinel > 0 {
			log.Printf("gemini thought signatures: %d from cache, %d sentinel", fromCache, sentinel)
		}
	}
	return body
}

// estimateTokens gives a rough token count for a message list (4 chars ≈ 1 token).
func estimateTokens(msgs []map[string]any) int {
	total := 0
	for _, m := range msgs {
		if content, ok := m["content"].(string); ok {
			total += len(content) / 4
		}
	}
	return total
}

// normalizeMaxTokens collapses the two OpenAI max-token spellings into
// "max_tokens". Clients on newer OpenAI SDKs send "max_completion_tokens",
// sometimes alongside "max_tokens"; Gemini's OpenAI-compatible endpoint
// rejects a body carrying both with a 400. When both are set, max_tokens wins.
func normalizeMaxTokens(m map[string]any) {
	v, has := m["max_completion_tokens"]
	if !has {
		return
	}
	if _, hasTokens := m["max_tokens"]; !hasTokens {
		m["max_tokens"] = v
	}
	delete(m, "max_completion_tokens")
}

// hasTools reports whether the request carries tool definitions.
func hasTools(raw map[string]any) bool {
	if raw == nil {
		return false
	}
	tools, ok := raw["tools"]
	if !ok {
		return false
	}
	switch t := tools.(type) {
	case []any:
		return len(t) > 0
	case []map[string]any:
		return len(t) > 0
	}
	return false
}

// toInt converts a JSON (float64) or YAML (int) number to int. Request bodies
// mix both once agent-profile defaults/overrides from the config are applied.
func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	}
	return 0, false
}
