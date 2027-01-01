package webui

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/RoyChong5053/mneme/engine"
	"github.com/RoyChong5053/mneme/jobs"
)

// The documents panel is the other half of the console. The vector side is
// "what did I learn about X"; this side is "where is that exact string".
//
// Nothing here walks the corpus. The listing comes from the vault's ledger
// and the search comes from ripgrep (or the built-in scanner), so the
// dashboard stays usable when the corpus has millions of files.

// docRow is one document in the listing.
type docRow struct {
	engine.DocEntry
	// DocsPath is the document path relative to the data-bank root, so the
	// dashboard can hand it to the index/preview endpoints unchanged.
	DocsPath string `json:"docs_path"`
}

// handleDocuments lists the documents of the vault, newest first. The listing
// is paged: offset/limit slice the ledger and the response carries the total
// so the dashboard can draw a pager without a second round trip.
func (h *Handler) handleDocuments(w http.ResponseWriter, r *http.Request) {
	channel := strings.TrimSpace(r.URL.Query().Get("channel"))
	// Browse filters: tags keep documents carrying ANY of them (prefix-aware),
	// exclude leaves channels out (the Library view hides agent noise by
	// default; the toggle simply stops sending it).
	tags := splitListParam(r.URL.Query().Get("tags"))
	exclude := splitListParam(r.URL.Query().Get("exclude"))
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 1000 {
			limit = n
		}
	}
	offset := 0
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}
	entries, total := h.eng.ListDocumentsFiltered(engine.DocListFilter{
		Channel: channel,
		Exclude: exclude,
		Tags:    tags,
	}, offset, limit)
	rows := make([]docRow, 0, len(entries))
	for _, e := range entries {
		rows = append(rows, docRow{DocEntry: e, DocsPath: h.eng.DocsPath(e.Path)})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"documents": rows,
		"channels":  h.eng.DocChannels(),
		"dir":       h.eng.DocumentsDir(),
		"dir_rel":   h.eng.DocumentsDirRel(),
		"count":     len(rows),
		"total":     total,
		"offset":    offset,
		"limit":     limit,
	})
}

// handleDocFacets aggregates the vault's tags and channels for the browse
// view: the facet sidebar of the Library panel.
func (h *Handler) handleDocFacets(w http.ResponseWriter, r *http.Request) {
	tags, channels, total := h.eng.DocFacets()
	writeJSON(w, http.StatusOK, map[string]any{
		"tags":     tags,
		"channels": channels,
		"total":    total,
	})
}

// handleDocTags re-tags one vaulted document: front-matter rewrite, a fresh
// ledger row (append-only, newest wins), and an in-place chunk-metadata patch
// in every collection that indexed it (no re-embedding, so tag_tree and BM25
// see the new tags right away).
func (h *Handler) handleDocTags(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string   `json:"path"`
		Tags []string `json:"tags"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid JSON: %w", err))
		return
	}
	path := strings.TrimSpace(body.Path)
	if path == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("path is required"))
		return
	}
	clean := make([]string, 0, len(body.Tags))
	seen := map[string]bool{}
	for _, t := range body.Tags {
		t = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(t), "#"))
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		clean = append(clean, t)
	}
	if err := h.eng.RetagDocument(path, clean); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := h.eng.AppendHistory(engine.HistoryEntry{Op: "retag", File: path, OK: true}); err != nil {
		log.Printf("history append failed: %v", err)
	}
	log.Printf("retag %s: [%s]", path, strings.Join(clean, ","))
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "path": path, "tags": clean})
}

// splitListParam splits a comma-separated query parameter into trimmed,
// non-empty items.
func splitListParam(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// handleDocumentSearch searches the raw documents of the vault.
func (h *Handler) handleDocumentSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	opts := engine.DocSearchOptions{
		Query:         q.Get("q"),
		Mode:          q.Get("mode"),
		Path:          q.Get("path"),
		Channel:       q.Get("channel"),
		Category:      q.Get("category"),
		Since:         q.Get("since"),
		Until:         q.Get("until"),
		Word:          boolParam(q.Get("word")),
		CaseSensitive: boolParam(q.Get("case_sensitive")),
		Context:       intParam(q.Get("context"), 0),
		Limit:         intParam(q.Get("limit"), 0),
		PerFile:       intParam(q.Get("per_file"), 0),
	}
	res, err := h.eng.SearchDocuments(opts)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// formatSplitSummary renders the manifest of a split document as text for the
// dashboard reader. The structured split manifest rides alongside it in the
// raw response so the UI can make each part clickable.
func formatSplitSummary(man *engine.SplitManifest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "This document was split into %d parts at ingest (original %s, threshold %d MB, split %s).\n\n",
		len(man.Parts), engine.HumanBytes(man.OriginalBytes), man.ThresholdMB, man.CreatedAt)
	b.WriteString("The original is kept whole — download it for the full text. Each part is indexed separately.\n\nParts:\n")
	for i, p := range man.Parts {
		sum := p.SHA256
		if len(sum) > 12 {
			sum = sum[:12]
		}
		fmt.Fprintf(&b, "  %d/%d  %s  (%s, sha256 %s…)\n", i+1, len(man.Parts), p.Rel, engine.HumanBytes(p.Bytes), sum)
	}
	return b.String()
}

// handleDocumentRaw reads one document out of the vault.
func (h *Handler) handleDocumentRaw(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimSpace(r.URL.Query().Get("path"))
	if rel == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("path is required"))
		return
	}
	doc, err := h.eng.ReadDocument(rel)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	body := doc.Body
	if doc.Split != nil {
		// A split original has no single body: answer with its part list so
		// the reader shows a summary and links to the parts instead of a
		// blank page.
		body = formatSplitSummary(doc.Split)
	}
	resp := map[string]any{
		"path":      doc.Rel,
		"docs_path": h.eng.DocsPath(doc.Rel),
		"meta":      doc.Meta,
		"body":      body,
	}
	if doc.Split != nil {
		resp["split"] = doc.Split
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleDocumentDownload streams one vault file back byte for byte (YAML
// front-matter included), for the reader's Download button. The dashboard
// fetches it with the admin token and saves it via a Blob, so the response
// never has to carry credentials in a URL. ServeContent provides Range
// requests and conditional GETs for large files.
func (h *Handler) handleDocumentDownload(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimSpace(r.URL.Query().Get("path"))
	if rel == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("path is required"))
		return
	}
	abs, err := h.eng.DocumentAbsPath(rel)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	f, err := os.Open(abs)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		writeErr(w, http.StatusNotFound, fmt.Errorf("document not found: %s", rel))
		return
	}
	name := filepath.Base(abs)
	if ct := mime.TypeByExtension(filepath.Ext(name)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	http.ServeContent(w, r, name, st.ModTime(), f)
}

// handleDocumentImport files a folder of raw material into the vault. It is
// a background job: a big folder takes minutes.
func (h *Handler) handleDocumentImport(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path       string   `json:"path"`
		Collection string   `json:"collection"`
		Tags       []string `json:"tags"`
		Reindex    bool     `json:"reindex"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid JSON: %w", err))
		return
	}
	path := strings.TrimSpace(body.Path)
	if path == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("path is required"))
		return
	}
	collection := strings.TrimSpace(body.Collection)
	reindex := body.Reindex || collection != ""
	job := h.jobs.Submit(jobs.KindImport, func() (any, error) {
		return h.eng.ImportDocuments(path, engine.DocChannelImport, collection, reindex, 0, body.Tags, nil)
	})
	writeJSON(w, http.StatusAccepted, job)
}

// handleDocumentSplit splits an oversized vault document into parts
// (manifest-driven, in place: the original stays whole for download and
// provenance) and, when a collection is given, queues one index job per
// part. Files within the split threshold are left alone.
func (h *Handler) handleDocumentSplit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path       string `json:"path"`
		Collection string `json:"collection"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid JSON: %w", err))
		return
	}
	rel := strings.TrimSpace(body.Path)
	if rel == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("path is required"))
		return
	}
	if _, err := h.eng.DocumentAbsPath(rel); err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	man, err := h.eng.SplitLargeDocument(rel)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if man == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":  "ok",
			"split":   false,
			"message": "document is within the split threshold — index it as one source",
		})
		return
	}
	resp := map[string]any{
		"status":   "ok",
		"split":    true,
		"parts":    len(man.Parts),
		"manifest": man,
	}
	if col := strings.TrimSpace(body.Collection); col != "" {
		if !collectionNameRe.MatchString(col) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("bad collection name (A-Za-z0-9_-, max 64, must start alnum)"))
			return
		}
		js := h.jobs.SubmitIndexParts(man, col, engine.BackendVectra, nil, false)
		ids := make([]string, 0, len(js))
		for _, j := range js {
			ids = append(ids, j.ID)
		}
		resp["job_ids"] = ids
	}
	writeJSON(w, http.StatusAccepted, resp)
}

// handleDocumentUpload files an uploaded file into the vault. The document
// is filed by machine: dated, categorized and named after its content hash.
func (h *Handler) handleDocumentUpload(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(maxUploadBytes); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("parse upload: %w", err))
		return
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("missing file field: %w", err))
		return
	}
	defer f.Close()
	if hdr.Size > maxUploadBytes {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("file too large (max 100MB)"))
		return
	}
	name := filepath.Base(hdr.Filename)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || strings.ContainsAny(name, `/\`) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid filename"))
		return
	}
	data, err := readAllLimited(f, maxUploadBytes)
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("read upload: %w", err))
		return
	}
	// The vault files UTF-8 text and nothing else. A file in another encoding
	// is refused here rather than converted: the refusal says what the bytes
	// are and which command would fix them, so the sender keeps the original
	// and the vault keeps bodies that match the files that produced them.
	if kind := engine.ClassifyText(data); kind != engine.TextUTF8 {
		writeErr(w, http.StatusBadRequest, engine.Refusal(name, kind))
		return
	}
	ext := strings.ToLower(filepath.Ext(name))
	if ext == "" {
		ext = ".md"
	}
	// Optional tags ride along with the upload (comma separated): they land in
	// the front-matter and, on the next index, in the chunk metadata.
	var tags []string
	if raw := strings.TrimSpace(r.FormValue("tags")); raw != "" {
		for _, p := range strings.Split(raw, ",") {
			if p = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(p), "#")); p != "" {
				tags = append(tags, p)
			}
		}
	}
	file, err := h.eng.FileDocument(engine.Document{
		Channel: engine.DocChannelUpload,
		Title:   name,
		Text:    string(data),
		Ext:     ext,
		Tags:    tags,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := h.eng.AppendHistory(engine.HistoryEntry{Op: "upload", File: file.Path, OK: true}); err != nil {
		log.Printf("history append failed: %v", err)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"path":     file.Rel,
		"abs":      file.Path,
		"deduped":  file.Deduped,
		"docsPath": h.eng.DocsPath(file.Rel),
	})
}

// boolParam reads a boolean query parameter.
func boolParam(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// intParam reads an integer query parameter with a fallback.
func intParam(v string, def int) int {
	if strings.TrimSpace(v) == "" {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return def
	}
	return n
}

// readAllLimited reads at most limit bytes.
func readAllLimited(r io.Reader, limit int64) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, limit+1))
}
