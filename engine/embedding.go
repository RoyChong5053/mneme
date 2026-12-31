package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// EmbeddingClient calls one-api's embedding endpoint.
//
// mneme is a thin client for the compute layer: it sends ONE request and waits
// for one-api's answer. There is no client-side timeout, retry, circuit breaker
// or backup endpoint here on purpose — channel selection, per-attempt timeouts,
// retry and failover all belong to one-api (and modeldeck behind it), and the
// hard wait gate belongs to the calling frontend (TavernLab mcp_timeout,
// opencode tool timeout, ...). Stacking a second set of timers/retries in
// mneme is what made recalls die at 95s/170s while the frontend was still
// willing to wait 300s.
//
// The request context is the only cancellation source: when the frontend's
// gate fires and closes the HTTP call, the in-flight embed is cancelled too.
// Until then mneme waits — slow is fine, only wrong is not.
type EmbeddingClient struct {
	baseURL string
	model   string
	apiKey  string

	// limiter caps concurrent BACKGROUND embedding POSTs so parallel searches /
	// index jobs cannot stampede a CPU-only fan-out. Its capacity follows the
	// compute mode through concurrency (GPU vs CPU fallback).
	limiter *dynLimiter

	// queryLimiter caps the INTERACTIVE embedding requests. It is separate
	// from the bulk limiter on purpose: a background index job must never
	// delay a query embed behind a queue of batch embeds.
	queryLimiter *dynLimiter

	concurrency func() int
}

// embedClass says who is asking for an embedding. It decides which limiter
// slot the request takes.
type embedClass int

const (
	// classQuery is an interactive request: a user waits for the answer.
	classQuery embedClass = iota
	// classBulk is a background request: an index job, a web ingest.
	classBulk
)

// defaultEmbedConcurrency bounds concurrent embedding POSTs when no compute
// mode is wired (standalone callers/tests). The engine overrides it.
const defaultEmbedConcurrency = 8

// dynLimiter is a counting semaphore whose capacity may change at runtime:
// GPU mode allows a few parallel embeds, the CPU fallback serializes.
type dynLimiter struct {
	mu    sync.Mutex
	cond  *sync.Cond
	limit int
	inUse int
}

func newDynLimiter(limit int) *dynLimiter {
	if limit < 1 {
		limit = 1
	}
	l := &dynLimiter{limit: limit}
	l.cond = sync.NewCond(&l.mu)
	return l
}

func (l *dynLimiter) setLimit(n int) {
	if n < 1 {
		n = 1
	}
	l.mu.Lock()
	if l.limit != n {
		l.limit = n
		l.cond.Broadcast()
	}
	l.mu.Unlock()
}

// acquire takes a slot. It always blocks until either a slot is free or ctx
// is cancelled — waiting in the queue is fine, giving up because the caller
// went away is the only reason to stop.
func (l *dynLimiter) acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	if l.inUse < l.limit {
		l.inUse++
		l.mu.Unlock()
		return nil
	}
	l.mu.Unlock()

	// Wake the wait loop when ctx is cancelled. context.AfterFunc is removed
	// when acquire returns, so a fast acquire leaves no background goroutine.
	stop := context.AfterFunc(ctx, func() {
		l.mu.Lock()
		l.cond.Broadcast()
		l.mu.Unlock()
	})
	defer stop()

	l.mu.Lock()
	defer l.mu.Unlock()
	for l.inUse >= l.limit {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.cond.Wait()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	l.inUse++
	return nil
}

func (l *dynLimiter) release() {
	l.mu.Lock()
	if l.inUse > 0 {
		l.inUse--
	}
	l.cond.Signal()
	l.mu.Unlock()
}

// SetConcurrencyProvider wires a callback returning the current concurrent
// BACKGROUND embedding-request cap. It is consulted on every bulk acquire so
// the cap tracks the compute mode (GPU vs CPU fallback) without a restart.
func (c *EmbeddingClient) SetConcurrencyProvider(f func() int) {
	c.concurrency = f
}

func (c *EmbeddingClient) acquire(ctx context.Context, class embedClass) error {
	switch class {
	case classQuery:
		if c.queryLimiter == nil {
			return nil
		}
		return c.queryLimiter.acquire(ctx)
	default:
		if c.limiter == nil {
			return nil
		}
		if c.concurrency != nil {
			c.limiter.setLimit(c.concurrency())
		}
		return c.limiter.acquire(ctx)
	}
}

func (c *EmbeddingClient) release(class embedClass) {
	switch class {
	case classQuery:
		if c.queryLimiter != nil {
			c.queryLimiter.release()
		}
	default:
		if c.limiter != nil {
			c.limiter.release()
		}
	}
}

// NewEmbeddingClient creates a new embedding client. It holds no timeout of
// its own: one-api decides how long an embed takes and the caller's context
// decides how long anyone is willing to wait.
func NewEmbeddingClient(baseURL, model, apiKey string) *EmbeddingClient {
	return &EmbeddingClient{
		baseURL:      baseURL,
		model:        model,
		apiKey:       apiKey,
		limiter:      newDynLimiter(defaultEmbedConcurrency),
		queryLimiter: newDynLimiter(1),
	}
}

// EmbeddingRequest represents a request to one-api's embedding endpoint
type EmbeddingRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

// EmbeddingResponse represents a response from one-api's embedding endpoint
type EmbeddingResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
		Index     int       `json:"index"`
	} `json:"data"`
}

// defaultEmbedBatchSize is the GPU fast path (RTX4060). The CPU slow path
// (LOQ down or VRAM full) should use 8 or lower via BatchSize.
const defaultEmbedBatchSize = 32

// CreateEmbeddings generates embeddings for the given texts with an explicit
// per-POST batch cap. Use CreateEmbeddings for the default (32); index jobs
// pass settings.embed_batch_size so CPU-only nights use 8.
//
// This is the INTERACTIVE path (a query embed during a search): it uses the
// query limiter, so a background ingest cannot delay it.
func (c *EmbeddingClient) CreateEmbeddings(ctx context.Context, texts []string) ([][]float32, error) {
	return c.createEmbeddings(ctx, texts, 0, classQuery, nil)
}

// CreateEmbeddingsBatched is CreateEmbeddings with a caller-chosen batch cap
// (<=0 = default). Batches are sent sequentially to preserve chunk order.
//
// This is the BACKGROUND path (index jobs, web ingests): it uses the bulk
// limiter.
func (c *EmbeddingClient) CreateEmbeddingsBatched(ctx context.Context, texts []string, batchSize int) ([][]float32, error) {
	return c.createEmbeddings(ctx, texts, batchSize, classBulk, nil)
}

// CreateEmbeddingsBatchedProgress is CreateEmbeddingsBatched with a progress
// callback fired after each successful batch (done, total). Index jobs use it
// so the long embedding leg reports movement instead of a frozen 0/0.
func (c *EmbeddingClient) CreateEmbeddingsBatchedProgress(ctx context.Context, texts []string, batchSize int, prog func(done, total int)) ([][]float32, error) {
	return c.createEmbeddings(ctx, texts, batchSize, classBulk, prog)
}

func (c *EmbeddingClient) createEmbeddings(ctx context.Context, texts []string, batchSize int, class embedClass, prog func(done, total int)) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	bs := batchSize
	if bs <= 0 {
		bs = defaultEmbedBatchSize
	}

	// Small input: single request (fast path, preserves old behavior)
	if len(texts) <= bs {
		req := EmbeddingRequest{Model: c.model, Input: texts}
		embeddings, err := c.callEndpoint(ctx, req, class)
		if err != nil {
			return nil, err
		}
		if prog != nil {
			prog(len(texts), len(texts))
		}
		return embeddings, nil
	}

	// Large input: batch sequentially to avoid timeouts
	all := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += bs {
		end := start + bs
		if end > len(texts) {
			end = len(texts)
		}
		batchReq := EmbeddingRequest{Model: c.model, Input: texts[start:end]}
		embeddings, err := c.callEndpoint(ctx, batchReq, class)
		if err != nil {
			return nil, fmt.Errorf("batch [%d:%d]/%d (batch_size=%d): %w", start, end, len(texts), bs, err)
		}
		all = append(all, embeddings...)
		if prog != nil {
			prog(end, len(texts))
		}
	}

	return all, nil
}

// callEndpoint sends one embedding POST and returns the parsed vectors. One
// attempt, no retry: a transport error or HTTP error is returned verbatim to
// the caller so the failure is visible (and one-api owns retrying/failover
// across channels — a second retry layer here just multiplies wall-clock
// time and hides which layer actually failed).
func (c *EmbeddingClient) callEndpoint(ctx context.Context, req EmbeddingRequest, class embedClass) ([][]float32, error) {
	if err := c.acquire(ctx, class); err != nil {
		return nil, err
	}
	defer c.release(class)
	return c.callEndpointWithClient(ctx, c.baseURL, req)
}

func (c *EmbeddingClient) callEndpointWithClient(ctx context.Context, baseURL string, req EmbeddingRequest) ([][]float32, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal embedding request: %w", err)
	}

	url := baseURL + "/v1/embeddings"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	httpReq.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("embedding request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("embedding API error %d: %s", resp.StatusCode, string(body))
	}

	var embeddingResp EmbeddingResponse
	if err := json.Unmarshal(body, &embeddingResp); err != nil {
		return nil, fmt.Errorf("failed to parse embedding response: %w", err)
	}

	// Sort by index and extract embeddings
	textCount := len(req.Input)
	embeddings := make([][]float32, textCount)
	for _, item := range embeddingResp.Data {
		if item.Index < textCount {
			embeddings[item.Index] = item.Embedding
		}
	}

	// Validate all embeddings were returned
	for i, emb := range embeddings {
		if emb == nil {
			return nil, fmt.Errorf("missing embedding for text %d", i)
		}
	}

	return embeddings, nil
}

// Ping tests connectivity to the embedding endpoint. Health probes are not a
// recall: they use a short 15s budget so the dashboard does not hang on a
// dead node. A single attempt, no retry.
func (c *EmbeddingClient) Ping() error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req := EmbeddingRequest{Model: c.model, Input: []string{"test"}}
	_, err := c.callEndpointWithClient(ctx, c.baseURL, req)
	return err
}
