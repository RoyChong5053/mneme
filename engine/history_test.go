package engine

import (
	"path/filepath"
	"testing"
)

func TestListHistoryFiltersAndPagesNewestFirst(t *testing.T) {
	dir := t.TempDir()
	e := &Engine{config: &EngineConfig{HistoryPath: filepath.Join(dir, "index_history.jsonl")}}
	rows := []HistoryEntry{
		{TS: "2026-01-01T00:00:01Z", Op: "index", File: "/docs/a.md", Collection: "book_cache", Chunks: 3, OK: true},
		{TS: "2026-01-01T00:00:02Z", Op: "index", File: "/docs/b.md", Collection: "other", Chunks: 4, OK: true},
		{TS: "2026-01-01T00:00:03Z", Op: "reindex", File: "/docs/a.md", Collection: "book_cache", Chunks: 5, OK: false, Error: "boom"},
		{TS: "2026-01-01T00:00:04Z", Op: "index", File: "/docs/c.md", Collection: "book_cache", Chunks: 6, OK: true},
	}
	for _, en := range rows {
		if err := e.AppendHistory(en); err != nil {
			t.Fatal(err)
		}
	}

	got, total, err := e.ListHistory(HistoryFilter{Collection: "book_cache"})
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(got) != 3 {
		t.Fatalf("got %d/%d rows, want 3/3", len(got), total)
	}
	if got[0].File != "/docs/c.md" || got[2].File != "/docs/a.md" {
		t.Fatalf("not newest-first: %v", []string{got[0].File, got[1].File, got[2].File})
	}

	got, total, err = e.ListHistory(HistoryFilter{Collection: "book_cache", Q: "A.MD"})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(got) != 2 || got[0].Op != "reindex" {
		t.Fatalf("q filter = %+v (total %d)", got, total)
	}

	ok := true
	got, total, err = e.ListHistory(HistoryFilter{Collection: "book_cache", OK: &ok, Offset: 1, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(got) != 1 || got[0].File != "/docs/a.md" {
		t.Fatalf("paged ok-only = %+v (total %d)", got, total)
	}

	// A collection with no rows returns an empty slice, not nil/error.
	got, total, err = e.ListHistory(HistoryFilter{Collection: "missing"})
	if err != nil || total != 0 || len(got) != 0 {
		t.Fatalf("missing collection = %+v, total %d, err %v", got, total, err)
	}
}
