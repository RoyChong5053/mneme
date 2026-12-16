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

	"github.com/RoyChong5053/rag-mcp-server/engine"
	"github.com/RoyChong5053/rag-mcp-server/jobs"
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
	entries, total := h.eng.ListDocumentsPaged(channel, offset, limit)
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
	writeJSON(w, http.StatusOK, map[string]any{
		"path":      doc.Rel,
		"docs_path": h.eng.DocsPath(doc.Rel),
		"meta":      doc.Meta,
		"body":      doc.Body,
	})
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
		Path       string `json:"path"`
		Collection string `json:"collection"`
		Reindex    bool   `json:"reindex"`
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
		return h.eng.ImportDocuments(path, engine.DocChannelImport, collection, reindex, 0, nil)
	})
	writeJSON(w, http.StatusAccepted, job)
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
	file, err := h.eng.FileDocument(engine.Document{
		Channel: engine.DocChannelUpload,
		Title:   name,
		Text:    string(data),
		Ext:     ext,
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
