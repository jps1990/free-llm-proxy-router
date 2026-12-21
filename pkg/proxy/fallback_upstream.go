package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/kaiser-data/free-llm-proxy-router/pkg/config"
)

func (fc *FallbackChain) callProvider(ctx context.Context, cfg config.ProviderConfig, body map[string]any) (*Response, error) {
	// The provider timeout bounds a buffered answer, and a stream only up to
	// its first content chunk: once tokens flow, a long answer from a slow
	// model may take longer, and the request deadline bounds it instead.
	parent := ctx
	ctx, cancelCall := context.WithCancel(ctx)
	stopTimer := func() bool { return true }
	providerTimeout, _ := time.ParseDuration(cfg.Timeout)
	if providerTimeout > 0 {
		stopTimer = time.AfterFunc(providerTimeout, cancelCall).Stop
	}
	// fallback.first_token_timeout: a shorter bound on a stream's wait for
	// its first content chunk, restarted by every reasoning chunk (a model
	// that thinks is not stalled). Only for streams, since a buffered answer
	// has no first token to watch, and only if shorter than the provider
	// timeout, which bounds the same wait. No closure escapes unless it is on.
	var firstToken *time.Timer
	var progress func()
	ft := fc.Cfg.Fallback.FirstTokenTimeout
	if ft > 0 && body["stream"] == true && (providerTimeout <= 0 || ft < providerTimeout) {
		firstToken = time.AfterFunc(ft, cancelCall)
		progress = func() { firstToken.Reset(ft) }
	}
	// firstTokenFired is known once the timer has been stopped (or failed to).
	firstTokenFired := func() bool { return firstToken != nil && !firstToken.Stop() }
	stopTimers := func() bool {
		if firstTokenFired() {
			stopTimer()
			return false
		}
		firstToken = nil // stopped in time; a later stop must not read as fired
		return stopTimer()
	}
	committed := false
	defer func() {
		if !committed {
			stopTimers()
			cancelCall()
		}
	}()
	// A transport error caused by one of our timers says which one fired
	// (the bare error is just "context canceled"). Error path only.
	withCause := func(err error) error {
		if err == nil || ctx.Err() == nil || parent.Err() != nil {
			return err
		}
		if firstTokenFired() {
			return fmt.Errorf("no first token within %s", ft)
		}
		if providerTimeout > 0 {
			return fmt.Errorf("provider timeout %s", providerTimeout)
		}
		return err
	}
	endpoint := strings.TrimRight(cfg.BaseURL, "/") + "/chat/completions"

	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encoding request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	h, v := cfg.ResolvedAuth()
	if v != "" && v != "Bearer " {
		req.Header.Set(h, v)
	}
	for k, val := range cfg.ExtraHeaders {
		req.Header.Set(k, val)
	}

	if body["stream"] == true {
		req.Header.Set("Accept", "text/event-stream")
	}

	resp, err := fc.HTTPClient.Do(req)
	if err != nil {
		return nil, withCause(err)
	}
	defer func() {
		if !committed {
			resp.Body.Close()
		}
	}()
	if resp.StatusCode == http.StatusOK && strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		body := io.Reader(resp.Body)
		if cfg.ID == "gemini" {
			body = newGeminiThoughtReader(resp.Body)
		}
		out, err := peekStream(resp.StatusCode, resp.Header, body, progress, fc.Cfg.Fallback.StreamCommitChunks)
		if err != nil || out.stream == nil {
			return out, withCause(err)
		}
		// Committed: the stream owns the connection; the timeouts end.
		if !stopTimers() {
			// A timeout fired just as the first chunk came in: the call's
			// context is already cancelled.
			return nil, withCause(context.DeadlineExceeded)
		}
		committed = true
		out.stream.onClose(func() { resp.Body.Close() })
		out.stream.onClose(cancelCall)
		return out, nil
	}

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading response: %w", err)
	}
	if int64(len(respBody)) > maxResponseBytes {
		// A chat answer this large is not one the proxy should hold in
		// memory on a 512 MB board; the chain moves on to the next provider.
		return nil, fmt.Errorf("response exceeds %d MB", maxResponseBytes>>20)
	}

	if cfg.ID == "gemini" && resp.StatusCode == http.StatusOK {
		respBody = StripGeminiThoughts(respBody)
		// Remember tool-call thought signatures so later turns of the same
		// session can replay them even if the client strips extra_content.
		if n := captureGeminiThoughtSignatures(respBody, fc.Signatures); n > 0 {
			log.Printf("gemini: captured %d thought signature(s) from response", n)
		}
	}

	out := &Response{
		StatusCode: resp.StatusCode,
		Header:     resp.Header,
		Body:       respBody,
	}
	if resp.StatusCode == http.StatusOK {
		// One parse for the model that answered (OpenRouter fills it in) and
		// for whether there is any output.
		out.UsedModel, out.emptyBody = parseCompletion(respBody)
		out.bodyChecked = true
	}
	return out, nil
}

// maxResponseBytes caps a buffered upstream body (an answer or an error),
// like maxRequestBodyBytes caps the client's. A var so tests can lower it.
var maxResponseBytes int64 = 16 << 20

// upstreamErrSnippet returns a short " (...)" suffix describing why an upstream
// call failed, for logging. It never includes request data or API keys.
func upstreamErrSnippet(resp *Response, err error) string {
	if err != nil {
		return fmt.Sprintf(" (%v)", err)
	}
	if resp == nil || len(resp.Body) == 0 {
		return ""
	}
	msg := strings.Join(strings.Fields(string(resp.Body)), " ")
	if len(msg) > 200 {
		msg = msg[:200] + "…"
	}
	return " (" + msg + ")"
}
