package njalla

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Sighery/gonjalla"
)

const nginx429 = `<html>
<head><title>429 Too Many Requests</title></head>
<body>
<center><h1>429 Too Many Requests</h1></center>
<hr><center>nginx</center>
</body>
</html>`

const recordsJSON = `{"jsonrpc": "2.0", "result": {"records": [
	{"id": "1", "name": "@", "type": "A", "content": "1.2.3.4", "ttl": 300}
]}}`

func testRetryClient(server *httptest.Server) *retryClient {
	c := newRetryClient()
	c.client = server.Client()
	c.maxRetries = 3
	c.baseBackoff = time.Millisecond
	c.maxBackoff = 5 * time.Millisecond
	return c
}

// failingServer answers the first `failures` requests with the given status
// and HTML body, then with a valid JSON-RPC response.
func failingServer(
	t *testing.T, failures int32, status int, calls *int32, bodies *[]string,
) *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			n := atomic.AddInt32(calls, 1)
			if bodies != nil {
				b, _ := io.ReadAll(r.Body)
				*bodies = append(*bodies, string(b))
			}
			if n <= failures {
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(status)
				io.WriteString(w, nginx429)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			io.WriteString(w, recordsJSON)
		},
	))
	t.Cleanup(server.Close)
	return server
}

func post(t *testing.T, ctx context.Context, rawURL string, body string) *http.Request {
	req, err := http.NewRequestWithContext(
		ctx, "POST", rawURL, bytes.NewBufferString(body),
	)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func TestRetryClientRetriesOn429(t *testing.T) {
	var calls int32
	var bodies []string
	server := failingServer(t, 2, http.StatusTooManyRequests, &calls, &bodies)

	payload := `{"method":"list-records"}`
	resp, err := testRetryClient(server).Do(
		post(t, context.Background(), server.URL, payload),
	)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	defer resp.Body.Close()

	if calls != 3 {
		t.Errorf("expected 3 calls, got %d", calls)
	}
	for i, b := range bodies {
		if b != payload {
			t.Errorf("request %d sent body %q, expected %q", i, b, payload)
		}
	}
}

func TestRetryClientRetriesOn5xx(t *testing.T) {
	var calls int32
	server := failingServer(t, 1, http.StatusBadGateway, &calls, nil)

	resp, err := testRetryClient(server).Do(
		post(t, context.Background(), server.URL, "{}"),
	)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	resp.Body.Close()

	if calls != 2 {
		t.Errorf("expected 2 calls, got %d", calls)
	}
}

func TestRetryClientGivesUpWithReadableError(t *testing.T) {
	var calls int32
	server := failingServer(t, 100, http.StatusTooManyRequests, &calls, nil)

	_, err := testRetryClient(server).Do(
		post(t, context.Background(), server.URL, "{}"),
	)
	if err == nil {
		t.Fatal("expected an error")
	}
	if calls != 4 {
		t.Errorf("expected 4 calls (1 + 3 retries), got %d", calls)
	}
	if !strings.Contains(err.Error(), "HTTP 429") {
		t.Errorf("error should mention the HTTP status, got: %s", err)
	}
}

func TestRetryClientDoesNotRetryClientErrors(t *testing.T) {
	var calls int32
	server := failingServer(t, 100, http.StatusForbidden, &calls, nil)

	_, err := testRetryClient(server).Do(
		post(t, context.Background(), server.URL, "{}"),
	)
	if err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("expected HTTP 403 error, got: %v", err)
	}
	if calls != 1 {
		t.Errorf("expected 1 call, got %d", calls)
	}
}

func TestRetryClientHonoursContextCancellation(t *testing.T) {
	var calls int32
	server := failingServer(t, 100, http.StatusTooManyRequests, &calls, nil)

	c := testRetryClient(server)
	c.baseBackoff = time.Hour
	c.maxBackoff = time.Hour

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := c.Do(post(t, ctx, server.URL, "{}"))
	if err == nil {
		t.Fatal("expected an error")
	}
	if time.Since(start) > 5*time.Second {
		t.Error("client kept waiting after the context was cancelled")
	}
}

func TestRetryClientRetryAfterHeader(t *testing.T) {
	c := newRetryClient()
	if got := c.backoff(0, "2"); got != 2*time.Second {
		t.Errorf("expected 2s from Retry-After, got %s", got)
	}
	if got := c.backoff(0, "3600"); got != c.maxBackoff {
		t.Errorf("expected Retry-After to be capped at %s, got %s", c.maxBackoff, got)
	}
}

func TestRetryClientLimitsConcurrency(t *testing.T) {
	var inFlight, peak int32
	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			n := atomic.AddInt32(&inFlight, 1)
			defer atomic.AddInt32(&inFlight, -1)
			for {
				p := atomic.LoadInt32(&peak)
				if n <= p || atomic.CompareAndSwapInt32(&peak, p, n) {
					break
				}
			}
			time.Sleep(20 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, recordsJSON)
		},
	))
	defer server.Close()

	c := testRetryClient(server)
	limit := cap(c.sem)

	done := make(chan struct{})
	for i := 0; i < limit*3; i++ {
		go func() {
			defer func() { done <- struct{}{} }()
			resp, err := c.Do(post(t, context.Background(), server.URL, "{}"))
			if err == nil {
				resp.Body.Close()
			}
		}()
	}
	for i := 0; i < limit*3; i++ {
		<-done
	}

	if peak > int32(limit) {
		t.Errorf("expected at most %d concurrent requests, got %d", limit, peak)
	}
}

// redirectTransport sends every request to the test server, so gonjalla's
// hardcoded API endpoint can be exercised end to end.
type redirectTransport struct {
	target *url.URL
}

func (rt redirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme = rt.target.Scheme
	req.URL.Host = rt.target.Host
	return http.DefaultTransport.RoundTrip(req)
}

func TestGonjallaListRecordsSurvivesRateLimit(t *testing.T) {
	var calls int32
	server := failingServer(t, 2, http.StatusTooManyRequests, &calls, nil)
	target, _ := url.Parse(server.URL)

	c := testRetryClient(server)
	c.client = &http.Client{Transport: redirectTransport{target: target}}

	previous := gonjalla.Client
	gonjalla.Client = c
	t.Cleanup(func() { gonjalla.Client = previous })

	records, err := gonjalla.ListRecords("token", "example.com")
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if len(records) != 1 || records[0].Content != "1.2.3.4" {
		t.Errorf("unexpected records: %+v", records)
	}
}
