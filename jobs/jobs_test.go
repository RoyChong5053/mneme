package jobs

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RoyChong5053/mneme/engine"
	"github.com/RoyChong5053/mneme/settings"
)

func TestSubmitAwaitResult(t *testing.T) {
	m := NewManager(nil, 2)
	j := m.Submit(KindSearch, func() (any, error) { return "ok", nil })
	got, done := m.Await(j.ID, time.Second)
	if !done {
		t.Fatal("expected the job to finish")
	}
	if got.State != StateDone || got.Result != "ok" {
		t.Fatalf("got %+v", got)
	}
}

func TestSubmitError(t *testing.T) {
	m := NewManager(nil, 2)
	j := m.Submit(KindSearch, func() (any, error) { return nil, fmt.Errorf("boom") })
	got, _ := m.Await(j.ID, time.Second)
	if got.State != StateError || got.Error != "boom" {
		t.Fatalf("got %+v", got)
	}
}

func TestAwaitTimesOutThenCompletes(t *testing.T) {
	m := NewManager(nil, 2)
	release := make(chan struct{})
	j := m.Submit(KindStore, func() (any, error) { <-release; return "late", nil })

	got, done := m.Await(j.ID, 30*time.Millisecond)
	if done {
		t.Fatal("expected a timeout while the task is blocked")
	}
	if got == nil || got.State != StateRunning {
		t.Fatalf("mid-flight job = %+v, want running", got)
	}

	close(release)
	got, done = m.Await(j.ID, time.Second)
	if !done || got.Result != "late" {
		t.Fatalf("after release: done=%v job=%+v", done, got)
	}
}

func TestListKindFilters(t *testing.T) {
	m := NewManager(nil, 2)
	a := m.Submit(KindSearch, func() (any, error) { return nil, nil })
	b := m.Submit(KindStore, func() (any, error) { return nil, nil })
	_, _ = m.Await(a.ID, time.Second)
	_, _ = m.Await(b.ID, time.Second)

	search := m.ListKind(KindSearch)
	if len(search) != 1 || search[0].Kind != KindSearch {
		t.Fatalf("ListKind(search) = %+v", search)
	}
	if n := len(m.List()); n != 2 {
		t.Fatalf("List() = %d, want 2", n)
	}
	if removed := m.Clear(); removed != 2 {
		t.Fatalf("Clear() = %d, want 2", removed)
	}
}

func TestIsRetryableIndexError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"503 no channels", fmt.Errorf("failed to embed chunks: batch [4728:4730]/10870 (batch_size=2): embedding API error 503: No available channels"), true},
		{"503 deck_busy", fmt.Errorf("failed to embed chunks: embedding API error 503: model busy: jina-v5-embed has 1/1 requests in flight"), true},
		{"429 rate limit", fmt.Errorf("embedding API error 429: too many requests"), true},
		{"408 timeout", fmt.Errorf("embedding API error 408: request timeout"), true},
		{"transport error", fmt.Errorf("embedding request failed: dial tcp: connection refused"), true},
		{"400 bad request", fmt.Errorf("embedding API error 400: invalid input"), false},
		{"401 auth", fmt.Errorf("embedding API error 401: unauthorized"), false},
		{"dimension conflict", fmt.Errorf("collection 'x' stores 1024-d vectors but the active embedding model returns 3-d: rebuild the collection"), false},
		{"read file failure", fmt.Errorf("failed to read file: no such file"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isRetryableIndexError(tc.err); got != tc.want {
				t.Fatalf("isRetryableIndexError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestIndexRetryDelay(t *testing.T) {
	want := []time.Duration{15 * time.Second, 30 * time.Second, 60 * time.Second, 120 * time.Second, 120 * time.Second}
	for i, w := range want {
		if got := indexRetryDelay(i + 1); got != w {
			t.Fatalf("indexRetryDelay(%d) = %s, want %s", i+1, got, w)
		}
	}
}

func newJobsTestEngine(t *testing.T, embedURL string) (*engine.Engine, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := &engine.EngineConfig{
		VectraDir:      dir + "/Vectra",
		DocsDir:        dir + "/docs",
		OneAPIBaseURL:  embedURL,
		EmbedModel:     "embedding",
		EmbedProvider:  "one-api",
		VectorDim:      3,
		VectorDistance: "Cosine",
		RegistryPath:   dir + "/collections.json",
		ChunkSize:      500,
		OverlapPercent: 30,
		ChunkStrategy:  "window",
		RerankEnabled:  false,
	}
	eng, err := engine.NewEngine(cfg, settings.New("", settings.Settings{ActiveBackend: engine.BackendVectra}))
	if err != nil {
		t.Fatal(err)
	}
	doc := dir + "/doc.txt"
	if err := os.WriteFile(doc, []byte("the quick brown fox jumps over the lazy dog"), 0o644); err != nil {
		t.Fatal(err)
	}
	return eng, doc
}

func TestIndexJobRetriesTransientEmbeddingFailure(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"model busy: jina-v5-embed has 1/1 requests in flight","type":"modeldeck_error","code":"deck_busy"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []any{map[string]any{"embedding": []float32{0.1, 0.2, 0.3}, "index": 0}},
		})
	}))
	defer srv.Close()

	eng, doc := newJobsTestEngine(t, srv.URL)
	m := NewManager(eng, 1)
	m.maxAttempts = 3
	m.sleep = func(time.Duration) {}

	job := m.SubmitIndex(doc, "testcol", "vectra", nil, false, nil, "")
	got, done := m.Await(job.ID, 5*time.Second)
	if !done {
		t.Fatal("job did not finish")
	}
	if got.State != StateDone {
		t.Fatalf("state = %s, error = %s", got.State, got.Error)
	}
	if got.Attempts != 2 {
		t.Fatalf("attempts = %d, want 2 (one transient retry)", got.Attempts)
	}
	if got.Error != "" || got.LastError != "" || got.RetryAt != "" {
		t.Fatalf("retry fields not cleared after success: %+v", got)
	}
	if calls.Load() != 2 {
		t.Fatalf("embedding calls = %d, want 2", calls.Load())
	}
}

func TestFailedIndexJobCanBeRetriedManually(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if fail.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"model busy: busy","type":"modeldeck_error","code":"deck_busy"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []any{map[string]any{"embedding": []float32{0.1, 0.2, 0.3}, "index": 0}},
		})
	}))
	defer srv.Close()

	eng, doc := newJobsTestEngine(t, srv.URL)
	m := NewManager(eng, 1)
	m.maxAttempts = 1 // no automatic retry: reach terminal error fast
	m.sleep = func(time.Duration) {}

	job := m.SubmitIndex(doc, "testcol", "vectra", nil, false, nil, "")
	got, done := m.Await(job.ID, 5*time.Second)
	if !done || got.State != StateError {
		t.Fatalf("expected failed job, got done=%v %+v", done, got)
	}
	if got.Error == "" {
		t.Fatal("failed job must carry an error message")
	}

	fail.Store(false)
	retried, err := m.RetryIndexJob(got.ID)
	if err != nil {
		t.Fatalf("RetryIndexJob: %v", err)
	}
	if retried.ID == got.ID {
		t.Fatalf("retry should queue a fresh job, got same id %s", retried.ID)
	}
	res, done := m.Await(retried.ID, 5*time.Second)
	if !done || res.State != StateDone {
		t.Fatalf("retried job did not succeed: done=%v %+v", done, res)
	}
	if res.Collection != "testcol" || res.ChunkSize != 0 || res.Strategy != "" {
		t.Fatalf("retry did not preserve job options: %+v", res)
	}
}

func TestRetryIndexJobErrors(t *testing.T) {
	m := NewManager(nil, 1)
	generic := m.Submit(KindSearch, func() (any, error) { return nil, fmt.Errorf("boom") })
	_, _ = m.Await(generic.ID, time.Second)
	if _, err := m.RetryIndexJob(generic.ID); err == nil {
		t.Fatal("expected error when retrying a non-index job")
	}
	if _, err := m.RetryIndexJob("job-does-not-exist"); err == nil {
		t.Fatal("expected error for unknown job")
	}
}

// Oversized documents split at submit time: one retryable job per part,
// each labelled [part N/M] and carrying the original's provenance.
func TestSubmitIndexFileSplitsOversizedDocument(t *testing.T) {
	// The fake embedder answers one vector per input text so batched
	// requests (many chunks) succeed.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		data := make([]any, len(req.Input))
		for i := range req.Input {
			data[i] = map[string]any{"embedding": []float32{0.1, 0.2, 0.3}, "index": i}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()

	dir := t.TempDir()
	docsDir := filepath.Join(dir, "documents")
	if err := os.MkdirAll(docsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &engine.EngineConfig{
		VectraDir:      filepath.Join(dir, "Vectra"),
		DocsDir:        filepath.Join(dir, "docs"),
		DocumentsDir:   docsDir,
		OneAPIBaseURL:  srv.URL,
		EmbedModel:     "embedding",
		EmbedProvider:  "one-api",
		VectorDim:      3,
		VectorDistance: "Cosine",
		RegistryPath:   filepath.Join(dir, "collections.json"),
		ChunkSize:      500,
		OverlapPercent: 30,
		ChunkStrategy:  "window",
	}
	eng, err := engine.NewEngine(cfg, settings.New("", settings.Settings{ActiveBackend: engine.BackendVectra, SplitThresholdMB: 1}))
	if err != nil {
		t.Fatal(err)
	}
	abs := filepath.Join(docsDir, "big.txt")
	// Just over the 1MB threshold: exactly two parts.
	if err := os.WriteFile(abs, []byte(strings.Repeat("a", (1<<20)+10)), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewManager(eng, 2)
	jobs, man, err := m.SubmitIndexFile("big.txt", abs, "testcol", "vectra", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if man == nil || len(man.Parts) != 2 || len(jobs) != 2 {
		t.Fatalf("expected 2 parts and 2 jobs, got man=%+v jobs=%d", man, len(jobs))
	}
	if jobs[0].Label != "[part 1/2] big.txt" || jobs[1].Label != "[part 2/2] big.txt" {
		t.Errorf("labels wrong: %q / %q", jobs[0].Label, jobs[1].Label)
	}
	if jobs[0].Metadata["original_file"] != "big.txt" || jobs[0].Metadata["part_index"] != "1" || jobs[0].Metadata["total_parts"] != "2" {
		t.Errorf("part metadata wrong: %+v", jobs[0].Metadata)
	}
	if jobs[1].Metadata["part_index"] != "2" {
		t.Errorf("second part metadata wrong: %+v", jobs[1].Metadata)
	}
	for _, j := range jobs {
		got, done := m.Await(j.ID, 60*time.Second)
		if !done || got.State != StateDone {
			t.Fatalf("part job %s: done=%v state=%s err=%s", j.ID, done, got.State, got.Error)
		}
		if got.TotalChunks == 0 || got.DoneChunks != got.TotalChunks {
			t.Errorf("part job progress not reported: %+v", got)
		}
	}
	// The manifest and every part exist on disk.
	for _, p := range man.Parts {
		if _, err := os.Stat(filepath.Join(docsDir, p.Rel)); err != nil {
			t.Errorf("part %s missing on disk: %v", p.Rel, err)
		}
	}
}
