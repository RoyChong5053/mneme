package webui

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/RoyChong5053/rag-mcp-server/engine"
	"github.com/RoyChong5053/rag-mcp-server/settings"
)

func newHistoryHandler(t *testing.T) (*Handler, *engine.Engine) {
	t.Helper()
	dir := t.TempDir()
	cfg := &engine.EngineConfig{
		VectraDir:    filepath.Join(dir, "Vectra"),
		Backend:      engine.BackendVectra,
		DocsDir:      dir,
		RegistryPath: filepath.Join(dir, "collections.json"),
		HistoryPath:  filepath.Join(dir, "logs", "index_history.jsonl"),
	}
	eng, err := engine.NewEngine(cfg, settings.New(filepath.Join(dir, "settings.json"), settings.Settings{}))
	if err != nil {
		t.Fatalf("engine: %v", err)
	}
	return New(eng, filepath.Join(dir, "audit.log"), dir, BuildInfo{}), eng
}

func TestCollectionLookupSeparatesPresentFromHistoryOnly(t *testing.T) {
	h, eng := newHistoryHandler(t)
	fs := eng.FileStore()
	if err := fs.CreateCollection("book_cache"); err != nil {
		t.Fatal(err)
	}
	present := "/docs/2026-01-01/upload/book/dune.md"
	gone := "/docs/2026-01-01/upload/book/gone.md"
	fs.UpdateCatalogMeta("book_cache", present, "aaaa", 500, 30, "window", "embed")
	for _, en := range []engine.HistoryEntry{
		{TS: "2026-01-02T03:04:05Z", Op: "index", File: present, Collection: "book_cache", Chunks: 7, OK: true},
		{TS: "2026-01-01T00:00:00Z", Op: "index", File: gone, Collection: "book_cache", Chunks: 2, OK: true},
		{TS: "2026-01-01T00:00:01Z", Op: "index", File: "/docs/never_failed.md", Collection: "book_cache", OK: false, Error: "x"},
	} {
		if err := eng.AppendHistory(en); err != nil {
			t.Fatal(err)
		}
	}

	check := func(q, wantStatus string) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/collections/book_cache/lookup?q="+url.QueryEscape(q), nil)
		h.Routes().ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("lookup %q = %d %s", q, rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out["status"] != wantStatus {
			t.Fatalf("lookup %q status = %v, want %s (%s)", q, out["status"], wantStatus, rec.Body.String())
		}
		return out
	}

	out := check("dune.md", "present")
	if out["source_total"].(float64) != 1 {
		t.Fatalf("present source_total = %v, want 1", out["source_total"])
	}
	check("gone.md", "history_only")
	// Failed attempts are visible but never imply membership.
	check("never_failed.md", "absent")
	check("missing-book.md", "absent")
}

func TestCollectionHistoryAndSourcesEndpoints(t *testing.T) {
	h, eng := newHistoryHandler(t)
	fs := eng.FileStore()
	if err := fs.CreateCollection("book_cache"); err != nil {
		t.Fatal(err)
	}
	fs.UpdateCatalogMeta("book_cache", "/docs/book.md", "sha", 500, 30, "window", "m")
	for _, en := range []engine.HistoryEntry{
		{TS: "2026-01-01T00:00:00Z", Op: "index", File: "/docs/book.md", Collection: "book_cache", Chunks: 2, OK: true},
		{TS: "2026-01-01T00:00:01Z", Op: "index", File: "/docs/other.md", Collection: "other", Chunks: 2, OK: true},
	} {
		if err := eng.AppendHistory(en); err != nil {
			t.Fatal(err)
		}
	}

	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, httptest.NewRequest("GET", "/api/collections/book_cache/history?q=book", nil))
	if rec.Code != 200 {
		t.Fatalf("history = %d %s", rec.Code, rec.Body.String())
	}
	var hist struct {
		Entries []engine.HistoryEntry `json:"entries"`
		Total   int                   `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &hist); err != nil {
		t.Fatal(err)
	}
	if hist.Total != 1 || len(hist.Entries) != 1 || hist.Entries[0].Collection != "book_cache" {
		t.Fatalf("history response = %+v", hist)
	}

	rec = httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, httptest.NewRequest("GET", "/api/collections/book_cache/sources?q=book", nil))
	if rec.Code != 200 {
		t.Fatalf("sources = %d %s", rec.Code, rec.Body.String())
	}
	var src struct {
		Sources []engine.SourceInfo `json:"sources"`
		Total   int                 `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &src); err != nil {
		t.Fatal(err)
	}
	if src.Total != 1 || len(src.Sources) != 1 || src.Sources[0].Name != "/docs/book.md" {
		t.Fatalf("sources response = %+v", src)
	}

	// Unknown collection is a 404, not an empty success.
	rec = httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, httptest.NewRequest("GET", "/api/collections/nope/lookup?q=x", nil))
	if rec.Code != 404 {
		t.Fatalf("lookup missing collection = %d, want 404", rec.Code)
	}
}
