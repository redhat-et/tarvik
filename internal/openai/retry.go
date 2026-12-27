package openai

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"sync/atomic"
	"time"
)

const (
	baseRetryDelay = time.Second
	maxRetryDelay  = 30 * time.Second
	// maxRetryAfter bounds how long a server can make the agent wait.
	maxRetryAfter = 2 * time.Minute
	maxStreamLine = 8 << 20
)

// send posts a chat completion request and retries temporary failures: a
// connection that fails, or status 408, 429, 500, 502, 503, or 504. Every attempt
// has its own timeout, which also covers reading the body, so the caller must
// call cancel after closing it. The last response is returned whatever its
// status. A timeout before the connection is ready, such as a TLS handshake
// timeout, is retried, because the server never got the request. A later
// timeout is not, because repeating slow requests makes an overloaded server
// slower.
func (p *OpenAICompatProvider) send(ctx context.Context, body []byte) (
	*http.Response, context.CancelFunc, error) {

	for attempt := 0; ; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, p.timeout)

		var connected atomic.Bool
		traceCtx := httptrace.WithClientTrace(attemptCtx, &httptrace.ClientTrace{
			GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
		})
		req, err := http.NewRequestWithContext(traceCtx, http.MethodPost,
			p.baseURL+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			cancel()
			return nil, nil, fmt.Errorf("failed to create request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+p.apiKey)

		resp, err := p.client.Do(req)
		var retry bool
		if err != nil {
			// The attempt's own timeout is the user's limit, also while connecting.
			retry = ctx.Err() == nil && attemptCtx.Err() == nil &&
				(!isTimeout(err) || !connected.Load())
		} else {
			retry = isTemporaryStatus(resp.StatusCode)
		}
		if !retry || attempt >= p.maxRetries {
			if err != nil {
				cancel()
				return nil, nil, err
			}
			return resp, cancel, nil
		}

		wait := backoff(p.retryDelay, attempt)
		attrs := []any{"retry", attempt + 1, "max_retries", p.maxRetries}
		if err != nil {
			attrs = append(attrs, "error", err)
		} else {
			attrs = append(attrs, "status", resp.StatusCode)
			if after, ok := retryAfter(resp.Header.Get("Retry-After"), time.Now()); ok {
				// Keep the jitter, so that agents told the same time spread out.
				wait += after
			}
			_, _ = io.CopyN(io.Discard, resp.Body, 64<<10)
			_ = resp.Body.Close()
			// The error body can stall until the attempt times out.
			if ctxErr := attemptCtx.Err(); ctxErr != nil {
				cancel()
				return nil, nil, fmt.Errorf("reading the body of status %d: %w",
					resp.StatusCode, ctxErr)
			}
		}
		cancel()
		slog.Warn("LLM request failed, retrying", append(attrs, "wait", wait)...)

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func isTemporaryStatus(code int) bool {
	switch code {
	case http.StatusRequestTimeout, http.StatusTooManyRequests,
		http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// backoff doubles the delay with each attempt and picks a random point in its
// upper half, so that many agents don't retry at the same moment.
func backoff(base time.Duration, attempt int) time.Duration {
	delay := maxRetryDelay
	if attempt < 10 {
		delay = min(base<<attempt, maxRetryDelay)
	}
	half := delay / 2
	return half + rand.N(half+1)
}

// retryAfter parses a Retry-After header: seconds or an HTTP date.
func retryAfter(value string, now time.Time) (time.Duration, bool) {
	if value == "" {
		return 0, false
	}
	var d time.Duration
	if secs, err := strconv.Atoi(value); err == nil {
		d = time.Duration(min(secs, int(maxRetryAfter/time.Second))) * time.Second
	} else if at, err := http.ParseTime(value); err == nil {
		d = at.Sub(now)
	} else {
		return 0, false
	}
	return min(max(d, 0), maxRetryAfter), true
}
