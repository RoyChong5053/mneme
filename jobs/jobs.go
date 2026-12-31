// Package jobs is the server's shared background-task registry. Both the
// management dashboard and the MCP tools submit here, so a long operation has
// one identity regardless of which surface started it.
//
// The design mirrors what makes mneme a "real" server rather than a
// synchronous MCP shim: a tool call waits a bounded time for a result and, if
// the work is not done, returns a job handle the caller can poll.
package jobs

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RoyChong5053/mneme/engine"
)

// Job states: queued (waiting for a worker slot) → running → done/error.
const (
	StateQueued  = "queued"
	StateRunning = "running"
	StateDone    = "done"
	StateError   = "error"
)

// Job kinds.
const (
	KindIndex  = "index"
	KindSearch = "search"
	KindStore  = "store"
	// KindWeb is a background web ingest: the pages a web_search found are
	// fetched, chunked and embedded while the caller has already moved on.
	KindWeb = "web"
	// KindImport files a folder of raw material into the documents vault.
	KindImport = "import"
)

// Job is one background task. Index jobs fill the dashboard fields
// (collection/backend/file/chunk options); generic MCP tasks (search/store)
// carry their result in Result. Every exported field is JSON so the existing
// dashboard API is unchanged.
type Job struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	State       string `json:"state"`
	Stage       string `json:"stage"`
	DoneChunks  int    `json:"done_chunks"`
	TotalChunks int    `json:"total_chunks"`
	Chunks      int    `json:"chunks"`
	Error       string `json:"error,omitempty"`
	Result      any    `json:"result,omitempty"`

	// Index-job dashboard fields.
	Collection string `json:"collection,omitempty"`
	Backend    string `json:"backend,omitempty"`
	File       string `json:"file,omitempty"`
	ChunkSize  int    `json:"chunk_size,omitempty"`
	Overlap    int    `json:"overlap,omitempty"`
	Strategy   string `json:"strategy,omitempty"`
	Rebuild    bool   `json:"rebuild,omitempty"`
	// Metadata is the per-call chunk metadata handed to the index (e.g.
	// original_file/part_index/total_parts for a part of a split document).
	// It is kept on the job so a retry re-indexes the same part with the
	// same provenance.
	Metadata map[string]string `json:"metadata,omitempty"`

	// Label is a human-readable title for the job: for a web ingest it is
	// the search query, so the dashboard says what is being filed instead of
	// showing an empty file name.
	Label string `json:"label,omitempty"`
	// PagesDone/PagesTotal track the pages of a web ingest.
	PagesDone  int `json:"pages_done,omitempty"`
	PagesTotal int `json:"pages_total,omitempty"`

	// Attempts/MaxAttempts expose automatic retries for transient embedding
	// failures (one-api/upstream busy or unreachable), so the dashboard shows
	// that a failed attempt is being retried instead of reporting a dead job.
	Attempts    int    `json:"attempts,omitempty"`
	MaxAttempts int    `json:"max_attempts,omitempty"`
	RetryAt     string `json:"retry_at,omitempty"`
	// LastError keeps the previous attempt's error while a retry is pending;
	// Error is reserved for a terminal failure.
	LastError string `json:"last_error,omitempty"`

	CreatedAt  string `json:"created_at"`
	FinishedAt string `json:"finished_at,omitempty"`

	done chan struct{} // closed when the job reaches done/error
}

// Manager runs background jobs. Index jobs are bounded by a worker pool so
// several large vectorizations cannot stampede the embedding backend; generic
// tasks rely on the engine's own embedding limiter for safety.
type Manager struct {
	eng    *engine.Engine
	sem    chan struct{} // index-job worker slots
	webSem chan struct{} // web-ingest worker slots
	mu     sync.Mutex
	seq    atomic.Uint64
	jobs   map[string]*Job
	order  []string

	// maxAttempts bounds automatic retries of an index job on a transient
	// embedding failure; sleep is overridable in tests.
	maxAttempts int
	sleep       func(time.Duration)
}

const (
	maxKeptJobs             = 50
	defaultIndexMaxAttempts = 5
	indexRetryBaseDelay     = 15 * time.Second
	indexRetryMaxDelay      = 120 * time.Second
)

// NewManager builds a manager with maxConcurrent index workers (<=0 => 2).
// eng may be nil for tests that only exercise generic tasks.
func NewManager(eng *engine.Engine, maxConcurrent int) *Manager {
	if maxConcurrent <= 0 {
		maxConcurrent = 2
	}
	return &Manager{
		eng:         eng,
		sem:         make(chan struct{}, maxConcurrent),
		webSem:      make(chan struct{}, 1),
		jobs:        make(map[string]*Job),
		maxAttempts: defaultIndexMaxAttempts,
		sleep:       time.Sleep,
	}
}

// newJob registers a queued job, trims the oldest finished jobs beyond the
// cap (never an in-flight one), and returns it.
func (m *Manager) newJob(kind string) *Job {
	job := &Job{
		ID:        fmt.Sprintf("job-%d", m.seq.Add(1)),
		Kind:      kind,
		State:     StateQueued,
		Stage:     "queued",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		done:      make(chan struct{}),
	}
	m.mu.Lock()
	m.jobs[job.ID] = job
	m.order = append(m.order, job.ID)
	for len(m.order) > maxKeptJobs {
		oldest := m.order[0]
		j := m.jobs[oldest]
		if j != nil && (j.State == StateQueued || j.State == StateRunning) {
			break
		}
		delete(m.jobs, oldest)
		m.order = m.order[1:]
	}
	m.mu.Unlock()
	return job
}

func (m *Manager) update(id string, fn func(*Job)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j, ok := m.jobs[id]; ok {
		fn(j)
	}
}

// finish marks a job terminal and wakes any Await waiter. Exactly once.
func (m *Manager) finish(id string, fn func(*Job)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return
	}
	fn(j)
	j.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	close(j.done)
}

// Submit runs a generic background task and returns the queued job. It does
// not consume an index worker slot: the expensive embedding step is bounded by
// the engine's limiter instead.
func (m *Manager) Submit(kind string, run func() (any, error)) *Job {
	job := m.newJob(kind)
	go func() {
		m.update(job.ID, func(j *Job) {
			j.State = StateRunning
			if j.Stage == "queued" {
				j.Stage = "running"
			}
		})
		res, err := run()
		m.finish(job.ID, func(j *Job) {
			if err != nil {
				j.State = StateError
				j.Stage = "failed"
				j.Error = err.Error()
				return
			}
			j.State = StateDone
			j.Stage = "done"
			j.Result = res
		})
	}()
	return m.Get(job.ID)
}

// WebProgress reports how far a web ingest has come.
type WebProgress struct {
	PagesDone  int
	PagesTotal int
	Chunks     int
}

// SubmitWeb queues a background web ingest.
//
// Web jobs share one worker slot on purpose: a search pages through its
// results in rank order, and two searches filing at once would double the
// load on the embedding backend for no gain. The caller has already been
// answered, so the job takes as long as it takes.
func (m *Manager) SubmitWeb(label, collection string, run func(prog func(WebProgress)) (any, error)) *Job {
	job := m.newJob(KindWeb)
	m.update(job.ID, func(j *Job) {
		j.Label = label
		j.Collection = collection
		j.Stage = "queued"
	})
	go func() {
		m.webSem <- struct{}{}
		defer func() { <-m.webSem }()
		m.update(job.ID, func(j *Job) {
			j.State = StateRunning
			j.Stage = "filing"
		})
		res, err := run(func(p WebProgress) {
			m.update(job.ID, func(j *Job) {
				j.PagesDone = p.PagesDone
				j.PagesTotal = p.PagesTotal
				j.DoneChunks = p.Chunks
				j.Chunks = p.Chunks
				j.Stage = fmt.Sprintf("filing page %d/%d", p.PagesDone, p.PagesTotal)
			})
		})
		m.finish(job.ID, func(j *Job) {
			if err != nil {
				j.State = StateError
				j.Stage = "failed"
				j.Error = err.Error()
				return
			}
			j.State = StateDone
			j.Stage = "done"
			j.Result = res
		})
	}()
	return m.Get(job.ID)
}

// SubmitIndex queues a file index job. absPath must already be jailed.
// backend is accepted for compatibility and always resolves to vectra
// to force where the vectors land. meta is per-call chunk metadata (may be
// nil) and label an optional dashboard title.
func (m *Manager) SubmitIndex(absPath, collection, backend string, opts *engine.ChunkOptions, rebuild bool, meta map[string]string, label string) *Job {
	size, overlap := 0, 0
	var strategy string
	if opts != nil {
		size, overlap = opts.Size, opts.OverlapPercent
		strategy = opts.Strategy
	}
	job := m.newJob(KindIndex)
	m.update(job.ID, func(j *Job) {
		j.Collection = collection
		j.Backend = backend
		j.File = absPath
		j.ChunkSize = size
		j.Overlap = overlap
		j.Strategy = strategy
		j.Rebuild = rebuild
		j.Metadata = meta
		j.Label = label
	})
	go m.runIndex(job, absPath, collection, backend, opts, rebuild, meta)
	return m.Get(job.ID)
}

// SubmitIndexFile is the dashboard entry point for indexing a vault
// document. Documents over the engine's split threshold are split into parts
// first (manifest-driven; stale parts of an earlier split are removed) and
// each part gets its own retryable job labelled [part N/M]; smaller files
// get one plain job. Returns the queued jobs and, when the file was split,
// the manifest describing the parts.
//
// rel is the document's vault-relative path; absPath its absolute path. A
// file outside the documents vault (rel == "") cannot be split through the
// vault API and is indexed as one file.
func (m *Manager) SubmitIndexFile(rel, absPath, collection, backend string, opts *engine.ChunkOptions, rebuild bool) ([]*Job, *engine.SplitManifest, error) {
	st, err := os.Stat(absPath)
	if err != nil {
		return nil, nil, err
	}
	// Parts (and files outside the vault) are indexed as-is: a line-aligned
	// part sits marginally over the threshold, and splitting it again would
	// nest .parts directories.
	if rel == "" || strings.Contains(rel, ".parts/") || st.Size() <= m.eng.SplitThresholdBytes() {
		return []*Job{m.SubmitIndex(absPath, collection, backend, opts, rebuild, nil, "")}, nil, nil
	}
	if rebuild {
		return nil, nil, fmt.Errorf("rebuild mode cannot index a split document: each part job would purge the collection and erase the other parts — purge the collection first, then index in append mode")
	}
	man, err := m.eng.SplitLargeDocument(rel)
	if err != nil {
		return nil, nil, err
	}
	if man == nil {
		// Within threshold after all: index as one file.
		return []*Job{m.SubmitIndex(absPath, collection, backend, opts, rebuild, nil, "")}, nil, nil
	}
	return m.SubmitIndexParts(man, collection, backend, opts, rebuild), man, nil
}

// SubmitIndexParts queues one index job per part of a split manifest. Each
// part carries the original's provenance (original_file/part_index/
// total_parts) so a hit says which document it came from, and a
// [part N/M] label so the dashboard tells the parts apart.
func (m *Manager) SubmitIndexParts(man *engine.SplitManifest, collection, backend string, opts *engine.ChunkOptions, rebuild bool) []*Job {
	base := filepath.Base(man.Original)
	out := make([]*Job, 0, len(man.Parts))
	for i, p := range man.Parts {
		abs, err := m.eng.DocumentAbsPath(p.Rel)
		if err != nil {
			log.Printf("split part %s: resolve failed: %v", p.Rel, err)
			continue
		}
		meta := map[string]string{
			"original_file": man.Original,
			"part_index":    strconv.Itoa(i + 1),
			"total_parts":   strconv.Itoa(len(man.Parts)),
		}
		out = append(out, m.SubmitIndex(abs, collection, backend, opts, rebuild, meta, fmt.Sprintf("[part %d/%d] %s", i+1, len(man.Parts), base)))
	}
	return out
}

func (m *Manager) runIndex(job *Job, absPath, collection, backend string, opts *engine.ChunkOptions, rebuild bool, meta map[string]string) {
	maxAttempts := m.maxAttempts
	if maxAttempts <= 0 {
		maxAttempts = defaultIndexMaxAttempts
	}
	m.update(job.ID, func(j *Job) {
		j.MaxAttempts = maxAttempts
		j.State = StateRunning
		j.Stage = "reading"
	})

	var (
		res     *engine.IndexResult
		err     error
		attempt int
	)
	for attempt = 1; attempt <= maxAttempts; attempt++ {
		res, err = m.runIndexAttempt(job, absPath, collection, backend, opts, rebuild, meta, attempt)
		if err == nil {
			break
		}
		if !isRetryableIndexError(err) || attempt == maxAttempts {
			break
		}
		delay := indexRetryDelay(attempt)
		retryAt := time.Now().Add(delay).UTC().Format(time.RFC3339)
		m.update(job.ID, func(j *Job) {
			j.State = StateRunning
			j.Stage = fmt.Sprintf("retrying in %s (attempt %d/%d)", delay.Round(time.Second), attempt+1, maxAttempts)
			j.RetryAt = retryAt
			j.LastError = err.Error()
			j.Error = ""
		})
		log.Printf("job %s: index %s attempt %d/%d failed: %v (retrying in %s)",
			job.ID, collection, attempt, maxAttempts, err, delay)
		m.sleep(delay)
	}

	m.finish(job.ID, func(j *Job) {
		j.Attempts = attempt
		j.RetryAt = ""
		if err != nil {
			j.State = StateError
			j.Stage = "failed"
			j.Error = err.Error()
			j.LastError = err.Error()
		} else {
			j.State = StateDone
			j.Stage = "done"
			j.Error = ""
			j.LastError = ""
			j.Chunks = res.ChunksIndexed
			j.DoneChunks = res.ChunksIndexed
			j.TotalChunks = res.ChunksIndexed
		}
		if m.eng != nil {
			op := "index"
			if rebuild {
				op = "reindex"
			}
			prov, model, dim, _ := m.eng.ActiveEmbedProvenance()
			var sum string
			if data, rerr := readFileSHA(absPath); rerr == nil {
				sum = data
			}
			if herr := m.eng.AppendHistory(engine.HistoryEntry{
				Op: op, File: absPath, SHA256: sum, Collection: collection, Backend: backend,
				Mode:   map[bool]string{true: "rebuild", false: "append"}[rebuild],
				Chunks: resChunks(res), EmbedProvider: prov, EmbedModel: model, VectorDim: dim,
				OK: err == nil, Error: errString(err),
			}); herr != nil {
				log.Printf("history append failed: %v", herr)
			}
		}
	})
}

// runIndexAttempt runs one attempt while holding an index worker slot. The
// slot is released before the retry backoff sleep so a waiting job can run
// while this one cools down.
func (m *Manager) runIndexAttempt(job *Job, absPath, collection, backend string, opts *engine.ChunkOptions, rebuild bool, meta map[string]string, attempt int) (*engine.IndexResult, error) {
	m.sem <- struct{}{} // wait for a worker slot
	defer func() { <-m.sem }()

	m.update(job.ID, func(j *Job) {
		j.State = StateRunning
		j.Stage = "reading"
		j.Attempts = attempt
		j.RetryAt = ""
	})
	// The engine reports two phases: "embedding" (the long leg — minutes to
	// hours on a CPU channel) and "upserting". Both move DoneChunks so the
	// dashboard never sits at a frozen 0/0.
	prog := func(phase string, done, total int) {
		m.update(job.ID, func(j *Job) {
			j.Stage = phase
			j.DoneChunks = done
			j.TotalChunks = total
		})
	}
	m.update(job.ID, func(j *Job) { j.Stage = "chunking+embedding" })
	if rebuild {
		return m.eng.ReindexDocumentOn(backend, absPath, collection, meta, opts, prog)
	}
	return m.eng.IndexDocumentOn(backend, absPath, collection, meta, opts, prog)
}

// indexRetryDelay is the backoff before the next attempt after `attempt`
// failed: 15s, 30s, 60s, 120s (capped). The longest wait outlasts one-api's
// 120s channel suspension window, so a job recovers on its own once the
// channel pool is back instead of sitting failed.
func indexRetryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	d := indexRetryBaseDelay
	for i := 1; i < attempt; i++ {
		d *= 2
		if d >= indexRetryMaxDelay {
			return indexRetryMaxDelay
		}
	}
	return d
}

var embedAPIStatusRe = regexp.MustCompile(`embedding api error\s+(\d{3})`)

// isRetryableIndexError distinguishes a transient embedding/upstream failure
// (one-api busy, no free channel, timeout, network blip) from a permanent
// one (bad request/auth, dimension/provenance conflict, unreadable file).
// Only transient failures earn another automatically scheduled attempt.
func isRetryableIndexError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	if m := embedAPIStatusRe.FindStringSubmatch(msg); len(m) == 2 {
		if code, convErr := strconv.Atoi(m[1]); convErr == nil {
			// 408 request timeout, 429 rate limit, 5xx upstream/capacity.
			return code == 408 || code == 429 || code >= 500
		}
	}
	if strings.Contains(msg, "embedding request failed:") ||
		strings.Contains(msg, "failed to read response:") ||
		strings.Contains(msg, "missing embedding for text") {
		return true
	}
	for _, marker := range []string{
		"no available channels",
		"deck_busy",
		"model busy:",
		"insufficient memory",
		"connection refused",
		"connection reset",
		"temporary failure",
		"temporarily unavailable",
		"network is unreachable",
		"i/o timeout",
	} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

// RetryIndexJob submits a fresh index job with the same file, collection,
// chunk options and mode as a failed index job. The original failed job stays
// in the list for its error trail; the dashboard follows the new job.
func (m *Manager) RetryIndexJob(id string) (*Job, error) {
	m.mu.Lock()
	j, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("job %s not found", id)
	}
	cp := *j
	m.mu.Unlock()
	if cp.Kind != KindIndex {
		return nil, fmt.Errorf("only index jobs can be retried")
	}
	if cp.State != StateError {
		return nil, fmt.Errorf("job %s is %s; only failed jobs can be retried", id, cp.State)
	}
	if cp.File == "" || cp.Collection == "" {
		return nil, fmt.Errorf("job %s has no source file or collection", id)
	}
	if st, err := os.Stat(cp.File); err != nil || st.IsDir() {
		return nil, fmt.Errorf("source file is no longer available")
	}
	if m.eng == nil {
		return nil, fmt.Errorf("engine is unavailable")
	}
	opts := &engine.ChunkOptions{Size: cp.ChunkSize, OverlapPercent: cp.Overlap, Strategy: cp.Strategy}
	return m.SubmitIndex(cp.File, cp.Collection, cp.Backend, opts, cp.Rebuild, cp.Metadata, cp.Label), nil
}

// Await blocks until the job reaches done/error or d elapses. d<0 waits
// indefinitely, d==0 returns immediately. The bool reports whether the job is
// terminal. A missing job counts as terminal.
func (m *Manager) Await(id string, d time.Duration) (*Job, bool) {
	m.mu.Lock()
	j, ok := m.jobs[id]
	var ch chan struct{}
	if ok {
		ch = j.done
	}
	m.mu.Unlock()
	if !ok {
		return nil, true
	}
	// Fast path: already finished (avoids the d==0 select race).
	select {
	case <-ch:
		return m.Get(id), true
	default:
	}
	if d == 0 {
		return m.Get(id), false
	}
	if d < 0 {
		<-ch
		return m.Get(id), true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ch:
		return m.Get(id), true
	case <-t.C:
		return m.Get(id), false
	}
}

// Get returns a copy of the job, or nil.
func (m *Manager) Get(id string) *Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return nil
	}
	cp := *j
	return &cp
}

// List returns copies newest-first.
func (m *Manager) List() []*Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listLocked(func(*Job) bool { return true })
}

// ListKind returns copies newest-first, filtered to one kind.
func (m *Manager) ListKind(kind string) []*Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listLocked(func(j *Job) bool { return j.Kind == kind })
}

// ListKinds returns copies newest-first, filtered to the given kinds.
func (m *Manager) ListKinds(kinds ...string) []*Job {
	want := map[string]bool{}
	for _, k := range kinds {
		want[k] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listLocked(func(j *Job) bool { return want[j.Kind] })
}

func (m *Manager) listLocked(keep func(*Job) bool) []*Job {
	out := make([]*Job, 0, len(m.order))
	for i := len(m.order) - 1; i >= 0; i-- {
		j := m.jobs[m.order[i]]
		if j == nil || !keep(j) {
			continue
		}
		cp := *j
		out = append(out, &cp)
	}
	return out
}

// Clear removes finished jobs and returns how many were dropped. Queued/running
// jobs are kept so an in-flight task is never hidden.
func (m *Manager) Clear() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := make([]string, 0, len(m.order))
	removed := 0
	for _, id := range m.order {
		j := m.jobs[id]
		if j != nil && (j.State == StateQueued || j.State == StateRunning) {
			kept = append(kept, id)
			continue
		}
		delete(m.jobs, id)
		removed++
	}
	m.order = kept
	return removed
}

func resChunks(res *engine.IndexResult) int {
	if res == nil {
		return 0
	}
	return res.ChunksIndexed
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func readFileSHA(absPath string) (string, error) {
	f, err := os.Open(absPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
