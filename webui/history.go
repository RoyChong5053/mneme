package webui

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/RoyChong5053/rag-mcp-server/engine"
)

// collectionHistory is the collection-scoped view of logs/index_history.jsonl.
// It answers "what was put into this collection, when, and did it work?" —
// separate from the server log tail on the same dashboard page.
func (h *Handler) handleCollectionHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := intParam(q.Get("limit"), 50)
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	offset := intParam(q.Get("offset"), 0)
	if offset < 0 {
		offset = 0
	}
	f := engine.HistoryFilter{
		Collection: r.PathValue("name"),
		Op:         strings.TrimSpace(q.Get("op")),
		Q:          strings.TrimSpace(q.Get("q")),
		Offset:     offset,
		Limit:      limit,
	}
	if v := strings.TrimSpace(q.Get("ok")); v != "" {
		b := v == "true" || v == "1"
		f.OK = &b
	}
	entries, total, err := h.eng.ListHistory(f)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if entries == nil {
		entries = []engine.HistoryEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"collection": f.Collection,
		"entries":    entries,
		"total":      total,
		"offset":     offset,
		"limit":      limit,
	})
}

func filterSources(all []engine.SourceInfo, q string) []engine.SourceInfo {
	needle := strings.ToLower(strings.TrimSpace(q))
	out := make([]engine.SourceInfo, 0, len(all))
	for _, s := range all {
		if needle != "" && !strings.Contains(strings.ToLower(s.Name), needle) {
			continue
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IndexedAt != out[j].IndexedAt {
			return out[i].IndexedAt > out[j].IndexedAt
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// handleCollectionSources lists the files actually present in a collection's
// catalog right now (the authoritative membership, unlike the append-only
// history which can outlive a prune or delete).
func (h *Handler) handleCollectionSources(w http.ResponseWriter, r *http.Request) {
	fs := h.eng.FileStore()
	if fs == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("no file store"))
		return
	}
	name := r.PathValue("name")
	sources, err := fs.ListSources(name)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	filtered := filterSources(sources, r.URL.Query().Get("q"))
	offset := intParam(r.URL.Query().Get("offset"), 0)
	if offset < 0 {
		offset = 0
	}
	limit := intParam(r.URL.Query().Get("limit"), 100)
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	total := len(filtered)
	if offset >= total {
		filtered = []engine.SourceInfo{}
	} else {
		end := total
		if offset+limit < end {
			end = offset + limit
		}
		filtered = filtered[offset:end]
	}
	if filtered == nil {
		filtered = []engine.SourceInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"collection": name,
		"sources":    filtered,
		"total":      total,
		"offset":     offset,
		"limit":      limit,
	})
}

// handleCollectionLookup answers the question directly: is this file/book in
// the collection right now? It combines the live catalog with the append-only
// history so "was indexed before but is gone now" is distinguishable from
// "never indexed".
func (h *Handler) handleCollectionLookup(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("q is required"))
		return
	}
	fs := h.eng.FileStore()
	if fs == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("no file store"))
		return
	}
	all, err := fs.ListSources(name)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	present := filterSources(all, q)
	entries, total, err := h.eng.ListHistory(engine.HistoryFilter{
		Collection: name, Q: q, Limit: 50,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	status := "absent"
	if len(present) > 0 {
		status = "present"
	} else if total > 0 {
		// Only a successful history row means it really was indexed at least
		// once. Failed attempts stay visible but do not imply membership.
		for _, en := range entries {
			if en.OK {
				status = "history_only"
				break
			}
		}
	}
	if present == nil {
		present = []engine.SourceInfo{}
	}
	if entries == nil {
		entries = []engine.HistoryEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"collection":    name,
		"q":             q,
		"status":        status,
		"sources":       present,
		"source_total":  len(present),
		"history":       entries,
		"history_total": total,
	})
}
