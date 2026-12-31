// Package indexnow pings search engines when a public page changes, via the
// IndexNow protocol. Disabled by default: enabling submits site URLs to
// Microsoft/Bing, so the operator opts in from the settings panel — the env
// variable only seeds the default.
package indexnow

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"time"

	"skin-nexus/server/internal/jobs"
	"skin-nexus/server/internal/outbound"
)

// DefaultEndpoint is the protocol's submission host.
const DefaultEndpoint = "https://api.indexnow.org/indexnow"

// MaxBatch is the protocol's per-request URL cap.
const MaxBatch = 10

var defaultClient = &http.Client{Timeout: 10 * time.Second, Transport: outbound.Transport(10*time.Second, nil), CheckRedirect: outbound.NoRedirect}

// KeyShape is the protocol's key format: 8-128 characters of [a-zA-Z0-9-_].
var KeyShape = regexp.MustCompile(`^[a-zA-Z0-9\-_]{8,128}$`)

// Client is safe for concurrent use. Enabled resolves per call so the
// settings-panel toggle applies without a restart.
type Client struct {
	Tasks    *jobs.Background
	Enabled  func() bool
	Key      string
	Host     string // site hostname, the "host" field per protocol
	Endpoint string // test seam; empty = DefaultEndpoint
	HTTP     *http.Client
}

func (c *Client) active() bool {
	return KeyShape.MatchString(c.Key) && c.Enabled != nil && c.Enabled()
}

// KeyFile reports the validation-file body and whether it should be served:
// only while the feature is on and the key is well-formed.
func (c *Client) KeyFile() (string, bool) {
	if !c.active() {
		return "", false
	}
	return c.Key, true
}

// Ready reports whether submissions would actually leave the box: the panel
// toggle is on and the key is well-formed. Manual admin actions check this
// before promising the operator anything.
func (c *Client) Ready() bool { return c.active() }

// BatchResult is the outcome of one Submit request. Status is the HTTP code
// (0 when the request never got an answer); Err carries a build/transport
// failure and is nil for any HTTP response.
type BatchResult struct {
	Status int
	Err    error
}

// Accepted reports whether the engine answered with a 2xx.
func (r BatchResult) Accepted() bool { return r.Err == nil && r.Status >= 200 && r.Status < 300 }

// SubmitResults pushes urls in chunks and returns one result per chunk in
// order. An inactive client or an empty list sends nothing and returns nil.
// A failed chunk never stops later chunks.
func (c *Client) SubmitResults(ctx context.Context, urls []string, batchSize int) []BatchResult {
	if !c.active() || len(urls) == 0 {
		return nil
	}
	if batchSize <= 0 {
		batchSize = MaxBatch
	}
	endpoint := c.Endpoint
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}
	httpc := c.HTTP
	if httpc == nil {
		httpc = defaultClient
	} else {
		clone := *httpc
		clone.CheckRedirect = outbound.NoRedirect
		if clone.Timeout <= 0 {
			clone.Timeout = defaultClient.Timeout
		}
		httpc = &clone
	}
	results := make([]BatchResult, 0, (len(urls)+batchSize-1)/batchSize)
	for start := 0; start < len(urls); start += batchSize {
		if ctx.Err() != nil {
			// A cancelled caller must not keep walking the remaining chunks:
			// the fork's bounded runner relies on this early exit. Each
			// untouched chunk is reported as a failed batch so Submit and the
			// M7 ledger still account for every URL.
			remaining := 1 + (len(urls)-start-1)/batchSize
			for i := 0; i < remaining; i++ {
				results = append(results, BatchResult{Err: ctx.Err()})
			}
			break
		}
		end := start + batchSize
		if end > len(urls) {
			end = len(urls)
		}
		body, _ := json.Marshal(map[string]any{"host": c.Host, "key": c.Key, "urlList": urls[start:end]})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			slog.Warn("indexnow: build request", "error", err)
			results = append(results, BatchResult{Err: err})
			continue
		}
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		resp, err := httpc.Do(req)
		if err != nil {
			slog.Warn("indexnow: submit", "error", err)
			results = append(results, BatchResult{Err: err})
			continue
		}
		// Drain small replies for connection reuse without buffering the peer's body.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
		_ = resp.Body.Close()
		if resp.StatusCode >= 300 {
			slog.Warn("indexnow: submit", "status", resp.StatusCode)
		}
		results = append(results, BatchResult{Status: resp.StatusCode})
	}
	return results
}

// Submit pushes urls in chunks and reports how many chunks the endpoint
// accepted or rejected, plus the first non-2xx status seen (0 when the
// failure was transport-level). Push stays silent for event traffic; a manual
// admin action needs these counts. A failed chunk never stops later chunks.
func (c *Client) Submit(ctx context.Context, urls []string, batchSize int) (acceptedBatches, failedBatches, firstFailStatus int) {
	for _, r := range c.SubmitResults(ctx, urls, batchSize) {
		if r.Accepted() {
			acceptedBatches++
			continue
		}
		failedBatches++
		if firstFailStatus == 0 && r.Status >= 300 {
			firstFailStatus = r.Status
		}
	}
	return acceptedBatches, failedBatches, firstFailStatus
}

// Push submits URLs in batches of at most MaxBatch. Failures are logged and
// never surfaced: search-engine notification is best-effort, not user work.
func (c *Client) Push(ctx context.Context, urls []string) {
	c.Submit(ctx, urls, MaxBatch)
}

// PushAsync fires Push on a bounded background goroutine — request handlers
// must not wait on a search engine.
func (c *Client) PushAsync(urls []string) {
	if !c.active() {
		return
	}
	urls = slices.Clone(urls)
	if !c.Tasks.TryGo(func(parent context.Context) {
		ctx, cancel := context.WithTimeout(parent, 10*time.Second)
		defer cancel()
		c.Push(ctx, urls)
	}) {
		slog.Warn("indexnow: background queue unavailable", "urls", len(urls))
	}
}
