package engine

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RoyChong5053/mneme/registry"
	"github.com/RoyChong5053/mneme/settings"
)

// colStore fails Search (or KeywordSearch) only for the collections named in
// fail / kwFail; everything else behaves like the underlying fake store.
type colStore struct {
	*fakeStore
	fail   map[string]error
	kwFail map[string]error
}

func (s *colStore) Search(collection string, vector []float32, limit int, threshold float64, filter map[string]any) ([]StoreSearchResult, error) {
	if err, ok := s.fail[collection]; ok {
		return nil, err
	}
	return s.fakeStore.Search(collection, vector, limit, threshold, filter)
}

func (s *colStore) KeywordSearch(collection string, query string, limit int, filter map[string]any) ([]StoreSearchResult, error) {
	if err, ok := s.kwFail[collection]; ok {
		return nil, err
	}
	return s.fakeStore.KeywordSearch(collection, query, limit, filter)
}

func newMultiTestEngine(t *testing.T, fail map[string]error) *Engine {
	t.Helper()
	fs := newFakeStore(true, "good", "bad", "worse")
	fs.results = []StoreSearchResult{{ID: 1, Score: 0.9, Payload: map[string]any{"text": "hit"}}}
	e := newTestEngine(t, settings.Settings{ActiveBackend: BackendVectra}, &colStore{fakeStore: fs, fail: fail}, newFakeStore(true))
	srv := fakeEmbeddingServer(t)
	e.embedding = NewEmbeddingClient(srv.URL, "embedding", "")
	return e
}

func TestSearchMultiHealthyCollection(t *testing.T) {
	e := newMultiTestEngine(t, nil)
	res, err := e.SearchMulti(context.Background(), "q", []string{"good"}, 5, false, 0, nil)
	if err != nil {
		t.Fatalf("healthy search failed: %v", err)
	}
	if len(res) != 1 || res[0].Text != "hit" {
		t.Fatalf("expected the healthy result, got %+v", res)
	}
}

// One failing library aborts the whole search with an error naming it. The
// old behaviour skipped it and returned partial results as if the recall had
// succeeded, which is exactly the silent degradation that made recall
// unreliable.
func TestSearchMultiFailingCollectionIsError(t *testing.T) {
	e := newMultiTestEngine(t, map[string]error{"bad": errors.New("connection reset by peer")})

	_, err := e.SearchMulti(context.Background(), "q", []string{"good", "bad"}, 5, false, 0, nil)
	if err == nil {
		t.Fatal("a failing collection must abort the search, not be skipped")
	}
	if !strings.Contains(err.Error(), "bad") || !strings.Contains(err.Error(), "connection reset by peer") {
		t.Fatalf("error should name the failing collection and cause, got: %v", err)
	}
}

// A keyword-search (BM25) failure is an error too — never a silent fall back
// to vector-only results.
func TestSearchMultiKeywordSearchFailureIsError(t *testing.T) {
	fs := newFakeStore(true, "good")
	fs.results = []StoreSearchResult{{ID: 1, Score: 0.9, Payload: map[string]any{"text": "hit"}}}
	cs := &colStore{fakeStore: fs, kwFail: map[string]error{"good": errors.New("bm25 index unreadable")}}
	e := newTestEngine(t, settings.Settings{ActiveBackend: BackendVectra, BM25Enabled: true}, cs, newFakeStore(true))
	srv := fakeEmbeddingServer(t)
	e.embedding = NewEmbeddingClient(srv.URL, "embedding", "")

	_, err := e.SearchMulti(context.Background(), "q", []string{"good"}, 5, false, 0, nil)
	if err == nil {
		t.Fatal("a BM25 failure must surface as an error, not degrade to vector-only")
	}
	if !strings.Contains(err.Error(), "keyword search failed") || !strings.Contains(err.Error(), "bm25 index unreadable") {
		t.Fatalf("error should report the keyword-search failure, got: %v", err)
	}
}

// A collection whose stored dimension differs from the query vector is an
// error naming the mismatch — never scored as garbage or silently skipped.
func TestSearchMultiDimMismatchIsError(t *testing.T) {
	e := newMultiTestEngine(t, nil)
	e.stores[BackendVectra].(*colStore).exists["dimcol"] = true
	if err := e.registry.Update("dimcol", func(en *registry.Entry) {
		en.Backend = BackendVectra
		en.VectorDim = 768 // fake embedding server returns 3-d
	}); err != nil {
		t.Fatalf("registry update: %v", err)
	}

	_, err := e.SearchMulti(context.Background(), "q", []string{"dimcol", "good"}, 5, false, 0, nil)
	if err == nil || !strings.Contains(err.Error(), "dim mismatch") {
		t.Fatalf("dim mismatch must abort the search with a dim-mismatch error, got: %v", err)
	}
}

// An explicitly requested disabled collection is an error, not a silent skip.
func TestSearchMultiDisabledCollectionIsError(t *testing.T) {
	e := newMultiTestEngine(t, nil)
	e.stores[BackendVectra].(*colStore).exists["offcol"] = true
	if err := e.registry.Update("offcol", func(en *registry.Entry) {
		en.Backend = BackendVectra
		en.Enabled = false
	}); err != nil {
		t.Fatalf("registry update: %v", err)
	}

	_, err := e.SearchMulti(context.Background(), "q", []string{"offcol", "good"}, 5, false, 0, nil)
	if err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("disabled collection must abort the search with a disabled error, got: %v", err)
	}
}

// An explicitly requested collection that does not exist is an error naming
// it — never a quiet zero-hit search that looks like a successful recall.
func TestSearchMultiUnknownCollectionIsError(t *testing.T) {
	e := newMultiTestEngine(t, nil)
	_, err := e.SearchMulti(context.Background(), "q", []string{"good", "nope"}, 5, false, 0, nil)
	if err == nil || !strings.Contains(err.Error(), "nope") || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unknown collection must abort the search with a not-found error, got: %v", err)
	}
}

// The single-collection / default path also reports a missing collection
// loudly instead of answering "no results found".
func TestSearchDefaultUnknownCollectionIsError(t *testing.T) {
	e := newMultiTestEngine(t, nil)
	_, err := e.SearchDefault(context.Background(), "q", "missing_col", 5, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "missing_col") || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing default collection must error, got: %v", err)
	}
}

// A rerank failure is an error, never a silent fall back to vector order —
// that silent swap is exactly what made recall mysteriously inconsistent.
func TestSearchRerankFailureIsError(t *testing.T) {
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad rerank request", http.StatusBadRequest)
	}))
	t.Cleanup(failSrv.Close)

	e := newMultiTestEngine(t, nil)
	// Two candidates: the rerank leg only runs for merged lists > 1.
	e.stores[BackendVectra].(*colStore).results = []StoreSearchResult{
		{ID: 1, Score: 0.9, Payload: map[string]any{"text": "one"}},
		{ID: 2, Score: 0.8, Payload: map[string]any{"text": "two"}},
	}
	e.rerank = NewRerankClient(failSrv.URL, "rerank", "", 4000, 8000)
	e.settings.Update(settings.Patch{RerankEnabled: boolPtr(true)})

	_, err := e.SearchDefault(context.Background(), "q", "good", 5, nil, nil)
	if err == nil {
		t.Fatal("expected the rerank failure to surface as an error")
	}
	if !strings.Contains(err.Error(), "rerank failed") {
		t.Fatalf("error should say rerank failed, got: %v", err)
	}
}

func boolPtr(b bool) *bool { return &b }

// mneme imposes no timeout of its own, but the caller's context is the wait
// gate: a cancelled/timed-out context must abort an in-flight embed instead of
// letting the search run to completion in the background.
func TestSearchHonoursCallerContext(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	t.Cleanup(slow.Close)

	e := newMultiTestEngine(t, nil)
	e.embedding = NewEmbeddingClient(slow.URL, "embedding", "")

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := e.SearchMulti(ctx, "q", []string{"good"}, 5, false, 0, nil)
	if err == nil {
		t.Fatal("expected the caller's cancelled context to fail the search")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("search did not stop when the caller's context fired (took %v)", elapsed)
	}
}
