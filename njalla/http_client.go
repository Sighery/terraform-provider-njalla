package njalla

import (
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// retryClient implements gonjalla.HTTPClient. Njalla's API sits behind an
// nginx rate limiter that answers with HTML error pages (429, 502, ...)
// which gonjalla would otherwise try to decode as JSON.
type retryClient struct {
	client      *http.Client
	sem         chan struct{}
	maxRetries  int
	baseBackoff time.Duration
	maxBackoff  time.Duration
}

func newRetryClient() *retryClient {
	return &retryClient{
		client:      &http.Client{Timeout: 60 * time.Second},
		sem:         make(chan struct{}, 4),
		maxRetries:  8,
		baseBackoff: 500 * time.Millisecond,
		maxBackoff:  30 * time.Second,
	}
}

func (c *retryClient) Do(req *http.Request) (*http.Response, error) {
	c.sem <- struct{}{}
	defer func() { <-c.sem }()

	var lastErr error
	for attempt := 0; attempt <= c.maxRetries; attempt++ {
		if attempt > 0 {
			if err := rewindBody(req); err != nil {
				return nil, err
			}
		}

		resp, err := c.client.Do(req)
		if err != nil {
			lastErr = err
			if !sleep(req, c.backoff(attempt, "")) {
				return nil, lastErr
			}
			continue
		}

		if resp.StatusCode == http.StatusOK && isJSON(resp) {
			return resp, nil
		}

		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		lastErr = fmt.Errorf(
			"njalla API returned HTTP %d (%s): %s",
			resp.StatusCode,
			resp.Header.Get("Content-Type"),
			strings.TrimSpace(string(snippet)),
		)

		if !retryable(resp.StatusCode) {
			return nil, lastErr
		}
		if !sleep(req, c.backoff(attempt, resp.Header.Get("Retry-After"))) {
			return nil, lastErr
		}
	}

	return nil, fmt.Errorf("giving up after %d retries: %w", c.maxRetries, lastErr)
}

func isJSON(resp *http.Response) bool {
	return strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json")
}

func retryable(status int) bool {
	return status == http.StatusTooManyRequests ||
		status == http.StatusOK || // 200 with a non-JSON body
		status >= http.StatusInternalServerError
}

func rewindBody(req *http.Request) error {
	if req.Body == nil || req.GetBody == nil {
		return nil
	}
	body, err := req.GetBody()
	if err != nil {
		return err
	}
	req.Body = body
	return nil
}

func (c *retryClient) backoff(attempt int, retryAfter string) time.Duration {
	if secs, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && secs > 0 {
		return min(time.Duration(secs)*time.Second, c.maxBackoff)
	}
	d := min(c.baseBackoff<<attempt, c.maxBackoff)
	return d/2 + time.Duration(rand.Int63n(int64(d/2)+1))
}

// sleep waits for d or until the request context is cancelled.
func sleep(req *http.Request, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-req.Context().Done():
		return false
	}
}
