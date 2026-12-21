package proxy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// Streaming counterpart of StripGeminiThoughts. Gemini's OpenAI-compatible
// endpoint sends a thinking model's reasoning inline, as "<thought>…</thought>"
// at the start of the content, and that tag can be split across SSE chunks.
// The filter holds text back only while it could still be the start of a
// thought block, so the answer is delayed by at most that much.

const (
	thoughtOpen  = "<thought>"
	thoughtClose = "</thought>"
)

type thoughtMode int

const (
	modeUndecided thoughtMode = iota // no answer text yet: might still open a thought
	modeThought                      // inside <thought>…, dropped until the close tag
	modeAnswer                       // the answer: passed through as it arrives
)

// maxGeminiHeld bounds the text one choice may hold back while looking for a
// thought block, and maxGeminiEvent bounds one SSE event. Past either, the
// stream fails before it is committed, so it falls back instead of buffering
// without limit or passing an unfiltered thought on.
const (
	maxGeminiHeld  = maxStreamPrefix
	maxGeminiEvent = maxStreamPrefix
)

var errGeminiStreamTooLarge = errors.New("gemini stream exceeds the thought-filter buffer limit")

// thoughtFilter is the per-choice state of the stream.
type thoughtFilter struct {
	mode     thoughtMode
	pending  string
	overflow bool
}

// feed takes the next piece of content and returns the part that is answer.
func (f *thoughtFilter) feed(s string) string {
	f.pending += s
	if len(f.pending) > maxGeminiHeld && f.mode != modeAnswer {
		f.overflow = true
		f.pending = ""
		return ""
	}
	var out strings.Builder
	for {
		switch f.mode {
		case modeUndecided:
			trimmed := strings.TrimLeft(f.pending, " \n")
			if strings.HasPrefix(trimmed, thoughtOpen) {
				f.pending = trimmed[len(thoughtOpen):]
				f.mode = modeThought
				continue
			}
			if trimmed == "" || strings.HasPrefix(thoughtOpen, trimmed) {
				return out.String() // could still become a thought: wait
			}
			out.WriteString(f.pending)
			f.pending = ""
			f.mode = modeAnswer
			return out.String()
		case modeThought:
			i := strings.Index(f.pending, thoughtClose)
			if i < 0 {
				return out.String()
			}
			f.pending = strings.TrimLeft(f.pending[i+len(thoughtClose):], " \n")
			f.mode = modeUndecided
		case modeAnswer:
			out.WriteString(f.pending)
			f.pending = ""
			return out.String()
		}
	}
}

// overflowed reports whether any choice exceeded maxGeminiHeld.
func (g *geminiThoughtReader) overflowed() bool {
	for _, f := range g.filters {
		if f.overflow {
			return true
		}
	}
	return false
}

// flush returns what is still held back at the end of the stream. An
// unclosed thought is returned raw, as StripGeminiThoughts leaves it.
func (f *thoughtFilter) flush() string {
	var out string
	switch f.mode {
	case modeThought:
		out = thoughtOpen + f.pending
	default:
		out = f.pending
	}
	f.pending = ""
	return out
}

// geminiThoughtReader rewrites a Gemini SSE body event by event: each choice's
// delta content goes through its thoughtFilter, everything else is untouched.
type geminiThoughtReader struct {
	src     *bufio.Reader
	out     bytes.Buffer
	filters map[int]*thoughtFilter
	done    bool
	err     error
	size    int // bytes of the event being read
}

// newGeminiThoughtReader wraps the body of a Gemini event stream.
func newGeminiThoughtReader(r io.Reader) io.Reader {
	return &geminiThoughtReader{src: bufio.NewReaderSize(r, streamReadBuffer), filters: map[int]*thoughtFilter{}}
}

func (g *geminiThoughtReader) Read(p []byte) (int, error) {
	for g.out.Len() == 0 {
		if g.done {
			return 0, g.err
		}
		g.nextEvent()
	}
	return g.out.Read(p)
}

// nextEvent reads one SSE event (lines up to a blank line) and queues its
// rewritten form. At the end of the input it flushes the filters.
func (g *geminiThoughtReader) nextEvent() {
	var lines []string
	var line strings.Builder
	for {
		frag, err := g.src.ReadSlice('\n')
		g.size += len(frag)
		if g.size > maxGeminiEvent {
			g.fail()
			return
		}
		if err == bufio.ErrBufferFull {
			line.Write(frag)
			continue
		}
		line.Write(frag)
		text := line.String()
		line.Reset()
		if err != nil {
			if text != "" {
				lines = append(lines, text)
			}
			g.finish(lines, err)
			return
		}
		if strings.TrimRight(text, "\r\n") == "" && len(lines) > 0 {
			lines = append(lines, text)
			g.size = 0
			g.emit(lines)
			return
		}
		lines = append(lines, text)
	}
}

// fail ends the stream with an error before anything unfiltered is emitted.
// Nothing queued for this event is sent, and the chain treats the error as a
// failed attempt, so it can still fall back.
func (g *geminiThoughtReader) fail() {
	g.out.Reset()
	g.filters = map[int]*thoughtFilter{}
	g.done = true
	g.err = errGeminiStreamTooLarge
}

// finish handles the end of input: pending event lines go out unchanged,
// then whatever the filters still hold.
func (g *geminiThoughtReader) finish(lines []string, err error) {
	if len(lines) > 0 {
		g.emit(lines)
	}
	g.flushAll()
	g.done = true
	g.err = err
}

// flushAll queues one synthetic event with the held text of every choice.
func (g *geminiThoughtReader) flushAll() {
	for i, f := range g.filters {
		if text := f.flush(); text != "" {
			g.writeContentEvent(i, text)
		}
	}
	g.filters = map[int]*thoughtFilter{}
}

func (g *geminiThoughtReader) writeContentEvent(index int, text string) {
	payload := map[string]any{"choices": []any{map[string]any{
		"index": index,
		"delta": map[string]any{"content": text},
	}}}
	b, _ := json.Marshal(payload)
	g.out.WriteString("data: " + string(b) + "\n\n")
}

// emit queues an event, rewriting its data line when a choice's content changed.
func (g *geminiThoughtReader) emit(lines []string) {
	var dataIdx []int
	var payload strings.Builder
	for i, line := range lines {
		l := strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(l, "data:") {
			if len(dataIdx) > 0 {
				payload.WriteByte('\n')
			}
			payload.WriteString(strings.TrimPrefix(strings.TrimPrefix(l, "data:"), " "))
			dataIdx = append(dataIdx, i)
		}
	}
	if len(dataIdx) == 0 {
		for _, line := range lines {
			g.out.WriteString(line)
		}
		return
	}
	raw := strings.TrimSpace(payload.String())
	if raw == "[DONE]" {
		g.flushAll()
		for _, line := range lines {
			g.out.WriteString(line)
		}
		return
	}
	var chunk map[string]any
	if json.Unmarshal([]byte(raw), &chunk) != nil {
		for _, line := range lines {
			g.out.WriteString(line)
		}
		return
	}
	changed := g.rewrite(chunk)
	if g.overflowed() {
		g.fail()
		return
	}
	if !changed {
		for _, line := range lines {
			g.out.WriteString(line)
		}
		return
	}
	rewritten, _ := json.Marshal(chunk)
	for i, line := range lines {
		if i == dataIdx[0] {
			g.out.WriteString("data: " + string(rewritten) + "\n")
		}
		if !isDataLine(i, dataIdx) {
			g.out.WriteString(line)
		}
	}
}

func isDataLine(i int, dataIdx []int) bool {
	for _, d := range dataIdx {
		if d == i {
			return true
		}
	}
	return false
}

// rewrite runs each choice's content through its filter. It reports whether
// anything changed.
func (g *geminiThoughtReader) rewrite(chunk map[string]any) bool {
	choices, _ := chunk["choices"].([]any)
	changed := false
	for ci, c := range choices {
		choice, _ := c.(map[string]any)
		delta, _ := choice["delta"].(map[string]any)
		if delta == nil {
			continue
		}
		f := g.filters[ci]
		if f == nil {
			f = &thoughtFilter{}
			g.filters[ci] = f
		}
		content, isStr := delta["content"].(string)
		if isStr {
			if out := f.feed(content); out != content {
				delta["content"] = out
				changed = true
			}
		}
		if choice["finish_reason"] != nil {
			if rest := f.flush(); rest != "" {
				prev, _ := delta["content"].(string)
				delta["content"] = prev + rest
				changed = true
			}
		}
	}
	return changed
}
