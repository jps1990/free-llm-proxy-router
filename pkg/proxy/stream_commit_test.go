package proxy

import (
	"net/http"
	"strings"
	"testing"
)

const twoChunkStream = `data: {"model":"m","choices":[{"delta":{"content":"Hi"}}]}

data: {"choices":[{"delta":{"content":"!"}}]}

data: [DONE]

`

func TestPeekStreamCommitsAfterNContentChunks(t *testing.T) {
	// One content chunk is not enough for commit=2, so the stream is held
	// back and the chain could still fall back. The second chunk commits it.
	resp, err := peekStream(200, http.Header{}, strings.NewReader(twoChunkStream), nil, 2)
	if err != nil || resp.stream == nil {
		t.Fatalf("want committed stream, got stream=%v err=%v", resp.stream != nil, err)
	}
	if !strings.Contains(string(resp.stream.prefix), `"Hi"`) || !strings.Contains(string(resp.stream.prefix), `"!"`) {
		t.Fatalf("committed prefix lost chunks:\n%s", resp.stream.prefix)
	}
}

func TestPeekStreamDeliversShortCompleteStreamWhole(t *testing.T) {
	// A stream that finishes with fewer content chunks than the threshold is
	// a real answer, not an empty one: it must be delivered, not retried.
	short := `data: {"model":"m","choices":[{"delta":{"content":"Hi"}}]}

data: [DONE]

`
	resp, err := peekStream(200, http.Header{}, strings.NewReader(short), nil, 5)
	if err != nil {
		t.Fatal(err)
	}
	if resp.stream == nil || resp.emptyStream {
		t.Fatalf("short complete stream was not delivered: stream=%v empty=%v", resp.stream != nil, resp.emptyStream)
	}
}

func TestPeekStreamWithoutContentStaysEmpty(t *testing.T) {
	none := "data: [DONE]\n\n"
	resp, err := peekStream(200, http.Header{}, strings.NewReader(none), nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !resp.emptyStream {
		t.Fatal("stream without content should be empty so it falls back")
	}
}
