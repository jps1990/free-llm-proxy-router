package proxy

import (
	"encoding/json"
	"strings"
)

// isEmptyTruncated reports whether a chat completion has no usable output
// because it hit max_tokens: empty content, no tool calls, finish_reason "length".
func isEmptyTruncated(body []byte) bool {
	var parsed struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content   *string `json:"content"`
				ToolCalls []any   `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(body, &parsed) != nil || len(parsed.Choices) == 0 {
		return false
	}
	c := parsed.Choices[0]
	empty := c.Message.Content == nil || strings.TrimSpace(*c.Message.Content) == ""
	return c.FinishReason == "length" && empty && len(c.Message.ToolCalls) == 0
}

// isEmptyCompletion reports whether a 200 body is not a usable chat
// completion: unparseable, without choices, or where no choice carries text
// content, tool calls or a function call. Reasoning-only output does not count.
// Adapted from PR #16 by BenediktChlopik.
func isEmptyCompletion(body []byte) bool {
	_, empty := parseCompletion(body)
	return empty
}

// parseCompletion reads, in one pass over a buffered 200 body, the model
// that answered and whether the body is empty (see isEmptyCompletion).
func parseCompletion(body []byte) (model string, empty bool) {
	var c struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content      any   `json:"content"`
				ToolCalls    []any `json:"tool_calls"`
				FunctionCall any   `json:"function_call"`
			} `json:"message"`
			Text string `json:"text"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &c); err != nil {
		return "", true
	}
	for _, ch := range c.Choices {
		m := ch.Message
		if len(m.ToolCalls) > 0 || m.FunctionCall != nil {
			return c.Model, false
		}
		if strings.TrimSpace(ch.Text) != "" || hasContent(m.Content) {
			return c.Model, false
		}
	}
	return c.Model, true
}

// hasContent reports whether a message "content" value (a string or an array
// of parts) holds anything beyond whitespace.
func hasContent(v any) bool {
	switch c := v.(type) {
	case string:
		return strings.TrimSpace(c) != ""
	case []any:
		for _, part := range c {
			m, ok := part.(map[string]any)
			if !ok {
				continue
			}
			if t, isText := m["text"].(string); isText {
				if strings.TrimSpace(t) != "" {
					return true
				}
			} else if len(m) > 0 {
				return true // non-text part (image, audio, ...)
			}
		}
	}
	return false
}
