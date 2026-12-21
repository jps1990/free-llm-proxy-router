package proxy

import (
	"encoding/json"
	"io"
	"strings"
	"testing"
)

// streamedAnswer runs an SSE body through the Gemini filter and returns the
// concatenated choice-0 content of every event it produced.
func streamedAnswer(t *testing.T, sse string) string {
	t.Helper()
	out, err := io.ReadAll(newGeminiThoughtReader(strings.NewReader(sse)))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, ev := range strings.Split(string(out), "\n\n") {
		payload := strings.TrimPrefix(strings.TrimSpace(ev), "data: ")
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			t.Fatalf("invalid event %q: %v", payload, err)
		}
		if len(chunk.Choices) > 0 {
			b.WriteString(chunk.Choices[0].Delta.Content)
		}
	}
	return b.String()
}

func sseContent(parts ...string) string {
	var b strings.Builder
	for _, p := range parts {
		c, _ := json.Marshal(p)
		b.WriteString(`data: {"choices":[{"index":0,"delta":{"content":` + string(c) + `}}]}` + "\n\n")
	}
	return b.String()
}

func TestGeminiStreamDropsThoughtSplitAcrossChunks(t *testing.T) {
	sse := sseContent("<tho", "ught>plan", "</thought>", "Answer", " text") +
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n" + "data: [DONE]\n\n"
	if got := streamedAnswer(t, sse); got != "Answer text" {
		t.Fatalf("got %q, want %q", got, "Answer text")
	}
}

func TestGeminiStreamPlainAnswerUnchanged(t *testing.T) {
	if got := streamedAnswer(t, sseContent("Hel", "lo")); got != "Hello" {
		t.Fatalf("got %q", got)
	}
}

func TestGeminiStreamSkipsLeadingWhitespaceBeforeThought(t *testing.T) {
	if got := streamedAnswer(t, sseContent(" \n<thought>x</thought>\n\nHi")); got != "Hi" {
		t.Fatalf("got %q, want %q", got, "Hi")
	}
}

func TestGeminiStreamUnclosedThoughtKeptRaw(t *testing.T) {
	// Matches StripGeminiThoughts, which leaves an unclosed thought in place.
	if got := streamedAnswer(t, sseContent("<thought>abc")); got != "<thought>abc" {
		t.Fatalf("got %q", got)
	}
}

func TestGeminiStreamFlushesHeldTextAtDone(t *testing.T) {
	// "<tho" could still be a thought; with no finish_reason it must come out
	// before [DONE] rather than be lost.
	sse := sseContent("<tho") + "data: [DONE]\n\n"
	if got := streamedAnswer(t, sse); got != "<tho" {
		t.Fatalf("got %q, want %q", got, "<tho")
	}
}

func TestGeminiStreamFailsWhenThoughtNeverCloses(t *testing.T) {
	// An unclosed thought that grows past the buffer limit must fail the
	// stream, not buffer forever and not leak the thought.
	big := strings.Repeat("x", maxGeminiHeld+10)
	r := newGeminiThoughtReader(strings.NewReader(sseContent("<thought>", big)))
	if _, err := io.ReadAll(r); err == nil {
		t.Fatal("expected an error for an oversized thought")
	}
}

func TestGeminiStreamFailsOnOversizedEvent(t *testing.T) {
	huge := "data: " + strings.Repeat("y", maxGeminiEvent+10) + "\n\n"
	if _, err := io.ReadAll(newGeminiThoughtReader(strings.NewReader(huge))); err == nil {
		t.Fatal("expected an error for an oversized event")
	}
}
