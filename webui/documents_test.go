package webui

import (
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/RoyChong5053/mneme/engine"
	"github.com/RoyChong5053/mneme/settings"
)

// newDocumentHandler builds a dashboard over an empty vault.
func newDocumentHandler(t *testing.T) (*Handler, *engine.Engine) {
	t.Helper()
	dir := t.TempDir()
	cfg := &engine.EngineConfig{
		VectraDir:    filepath.Join(dir, "Vectra"),
		Backend:      engine.BackendVectra,
		DocsDir:      dir,
		DocumentsDir: filepath.Join(dir, "documents"),
		RegistryPath: filepath.Join(dir, "collections.json"),
	}
	eng, err := engine.NewEngine(cfg, settings.New(filepath.Join(dir, "settings.json"), settings.Settings{}))
	if err != nil {
		t.Fatalf("engine: %v", err)
	}
	return New(eng, filepath.Join(dir, "audit.log"), dir, BuildInfo{}), eng
}

// The listing comes from the ledger, never from a walk of the corpus.
func TestDocumentsListingUsesTheLedger(t *testing.T) {
	h, eng := newDocumentHandler(t)
	if _, err := eng.FileDocument(engine.Document{
		Channel: "web", Title: "A page", Text: "the body of the page",
	}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/documents?limit=10", nil)
	rec := httptest.NewRecorder()
	h.handleDocuments(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Count     int               `json:"count"`
		Documents []engine.DocEntry `json:"documents"`
		Channels  map[string]int    `json:"channels"`
		Dir       string            `json:"dir"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Count != 1 {
		t.Fatalf("expected 1 document, got %d", resp.Count)
	}
	if resp.Documents[0].Title != "A page" {
		t.Errorf("unexpected title: %q", resp.Documents[0].Title)
	}
	if resp.Channels["web"] != 1 {
		t.Errorf("expected 1 web document, got %v", resp.Channels)
	}
}

// The listing is paged: offset/limit slice the ledger and the response
// carries the total, so the dashboard can draw a pager in one round trip.
func TestDocumentsListingIsPaged(t *testing.T) {
	h, eng := newDocumentHandler(t)
	for i := 0; i < 5; i++ {
		if _, err := eng.FileDocument(engine.Document{
			Channel: "web", Title: "page " + string(rune('a'+i)), Text: "body of page " + string(rune('a'+i)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	// First page: two of five, total says five.
	req := httptest.NewRequest("GET", "/api/documents?limit=2&offset=0", nil)
	rec := httptest.NewRecorder()
	h.handleDocuments(rec, req)
	var page struct {
		Documents []engine.DocEntry `json:"documents"`
		Total     int               `json:"total"`
		Offset    int               `json:"offset"`
		Limit     int               `json:"limit"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 5 || page.Offset != 0 || page.Limit != 2 {
		t.Fatalf("meta = %+v, want total 5 offset 0 limit 2", page)
	}
	if len(page.Documents) != 2 {
		t.Fatalf("page 1 should hold 2 documents, got %d", len(page.Documents))
	}
	// Second page: the remaining three, and it must not repeat page 1.
	req = httptest.NewRequest("GET", "/api/documents?limit=2&offset=2", nil)
	rec = httptest.NewRecorder()
	h.handleDocuments(rec, req)
	var page2 struct {
		Documents []engine.DocEntry `json:"documents"`
		Total     int               `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page2); err != nil {
		t.Fatal(err)
	}
	if page2.Total != 5 || len(page2.Documents) != 2 {
		t.Fatalf("page 2 = total %d, %d documents, want 5 and 2", page2.Total, len(page2.Documents))
	}
	for _, a := range page.Documents {
		for _, b := range page2.Documents {
			if a.Path == b.Path {
				t.Errorf("pages overlap on %q", a.Path)
			}
		}
	}
	// A channel filter pages over the filtered set, not the whole ledger.
	req = httptest.NewRequest("GET", "/api/documents?channel=web&limit=10&offset=0", nil)
	rec = httptest.NewRecorder()
	h.handleDocuments(rec, req)
	var filtered struct {
		Total int `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &filtered); err != nil {
		t.Fatal(err)
	}
	if filtered.Total != 5 {
		t.Errorf("channel-filtered total = %d, want 5", filtered.Total)
	}
	// An offset past the end is clamped, not an error.
	req = httptest.NewRequest("GET", "/api/documents?limit=10&offset=99", nil)
	rec = httptest.NewRecorder()
	h.handleDocuments(rec, req)
	if rec.Code != 200 {
		t.Errorf("offset past the end should clamp, got %d", rec.Code)
	}
}

// The search returns the document's identity, not just a file name.
func TestDocumentSearchReturnsIdentity(t *testing.T) {
	h, eng := newDocumentHandler(t)
	if _, err := eng.FileDocument(engine.Document{
		Channel: "web", Title: "Hydroponics primer", URL: "https://example.com/hydro",
		Text: "nutrient solutions explained",
	}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/documents/search?q=nutrient", nil)
	rec := httptest.NewRecorder()
	h.handleDocumentSearch(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Engine    string                `json:"engine"`
		Documents []engine.DocSearchHit `json:"documents"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Documents) != 1 {
		t.Fatalf("expected 1 hit, got %d", len(resp.Documents))
	}
	hit := resp.Documents[0]
	if hit.Title != "Hydroponics primer" {
		t.Errorf("the hit should carry the title, got %q", hit.Title)
	}
	if hit.URL != "https://example.com/hydro" {
		t.Errorf("the hit should carry the url, got %q", hit.URL)
	}
	if len(hit.Matches) != 1 || hit.Matches[0].Line != 1 {
		t.Errorf("unexpected matches: %+v", hit.Matches)
	}
}

// A path that leaves the vault must be refused.
func TestDocumentRawRefusesEscape(t *testing.T) {
	h, _ := newDocumentHandler(t)
	req := httptest.NewRequest("GET", "/api/documents/raw?path=../../etc/passwd", nil)
	rec := httptest.NewRecorder()
	h.handleDocumentRaw(rec, req)
	if rec.Code == 200 {
		t.Fatalf("a path that escapes the vault must be refused: %s", rec.Body.String())
	}
}

// An upload lands in the vault, named by machine.
func TestDocumentUploadFilesIntoTheVault(t *testing.T) {
	h, eng := newDocumentHandler(t)
	body := strings.NewReader("uploaded content")
	req := httptest.NewRequest("POST", "/api/documents/upload", body)
	req.Header.Set("Content-Type", "multipart/form-data")
	// A multipart body is fiddly to hand-roll; use the standard writer.
	var buf strings.Builder
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "note.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte("uploaded content")); err != nil {
		t.Fatal(err)
	}
	mw.Close()
	req = httptest.NewRequest("POST", "/api/documents/upload", strings.NewReader(buf.String()))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.handleDocumentUpload(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resp.Path, "upload/") {
		t.Errorf("the upload should land in the upload channel: %q", resp.Path)
	}
	if _, err := os.Stat(filepath.Join(eng.DocumentsDir(), filepath.FromSlash(resp.Path))); err != nil {
		t.Fatalf("the document was not written: %v", err)
	}
}

// An upload that is not UTF-8 is refused with the reason and the command that
// would fix it. A UTF-16 book saved by Windows used to come back as
// "binary files are not filed", which described neither the cause nor the fix.
func TestDocumentUploadRefusesNonUTF8WithAReason(t *testing.T) {
	h, eng := newDocumentHandler(t)
	tests := []struct {
		name string
		data []byte
		want []string
	}{
		{
			"book.txt",
			append([]byte{0xFF, 0xFE}, utf16LE("不焦虑了\r\n第一章\r\n")...),
			[]string{"not UTF-8", "UTF-16LE", "iconv -f UTF-16LE -t UTF-8"},
		},
		{
			"note.txt",
			[]byte{0xC4, 0xE3, 0xBA, 0xC3, 0x0D, 0x0A}, // 你好 in GBK
			[]string{"not valid UTF-8", "iconv -f GB18030 -t UTF-8"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := len(listVault(t, eng))
			rec := httptest.NewRecorder()
			h.handleDocumentUpload(rec, uploadRequest(t, tc.name, tc.data))
			if rec.Code != 400 {
				t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}
			var resp struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.want {
				if !strings.Contains(resp.Error, want) {
					t.Errorf("error is missing %q: %s", want, resp.Error)
				}
			}
			if after := len(listVault(t, eng)); after != before {
				t.Errorf("a refused upload must not reach the vault: %d -> %d", before, after)
			}
		})
	}
}

// A UTF-8 upload is filed as before; the gate only refuses what it should.
func TestDocumentUploadAcceptsUTF8(t *testing.T) {
	h, _ := newDocumentHandler(t)
	rec := httptest.NewRecorder()
	h.handleDocumentUpload(rec, uploadRequest(t, "chapter.txt", []byte("第一章\r\n不焦虑了\r\n")))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
}

// uploadRequest builds the multipart body the dashboard sends.
func uploadRequest(t *testing.T, name string, data []byte) *http.Request {
	t.Helper()
	var buf strings.Builder
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	mw.Close()
	req := httptest.NewRequest("POST", "/api/documents/upload", strings.NewReader(buf.String()))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

// listVault returns the documents currently filed, so a test can prove a
// refusal left nothing behind.
func listVault(t *testing.T, eng *engine.Engine) []string {
	t.Helper()
	entries := eng.ListDocuments("", 1000)
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Path)
	}
	return out
}

// utf16LE encodes s as UTF-16LE without a BOM.
func utf16LE(s string) []byte {
	units := utf16.Encode([]rune(s))
	out := make([]byte, 0, len(units)*2)
	for _, u := range units {
		out = append(out, byte(u), byte(u>>8))
	}
	return out
}

// The download endpoint streams the vault file byte for byte (front-matter
// included), honours Range requests, and refuses to leave the vault.
func TestDocumentDownloadStreamsOriginalFile(t *testing.T) {
	h, eng := newDocumentHandler(t)
	file, err := eng.FileDocument(engine.Document{
		Channel: engine.DocChannelUpload,
		Title:   "my book",
		Text:    "# Chapter 1\nhello book\n",
	})
	if err != nil {
		t.Fatalf("file document: %v", err)
	}

	req := httptest.NewRequest("GET", "/api/documents/download?path="+file.Rel, nil)
	rec := httptest.NewRecorder()
	h.handleDocumentDownload(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "# Chapter 1\nhello book") {
		t.Fatalf("download should stream the original body, got %q", body)
	}
	if !strings.Contains(body, "title:") {
		t.Fatalf("download should keep the front-matter, got %q", body)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
		t.Fatalf("Content-Disposition = %q, want attachment", cd)
	}

	// Range: the first five bytes only.
	req = httptest.NewRequest("GET", "/api/documents/download?path="+file.Rel, nil)
	req.Header.Set("Range", "bytes=0-4")
	rec = httptest.NewRecorder()
	h.handleDocumentDownload(rec, req)
	if rec.Code != 206 || rec.Body.Len() != 5 {
		t.Fatalf("range request: status = %d, %d bytes", rec.Code, rec.Body.Len())
	}

	// A path escaping the vault is refused.
	req = httptest.NewRequest("GET", "/api/documents/download?path=../settings.json", nil)
	rec = httptest.NewRecorder()
	h.handleDocumentDownload(rec, req)
	if rec.Code != 404 {
		t.Fatalf("escape attempt: status = %d, want 404", rec.Code)
	}
}

// The browse view filters the ledger differently from search: the agent
// channel stays out unless asked for, and tag facets match hierarchically
// downward (a parent filter catches subtree documents; a subtree filter does
// not catch the parent, so a chip's count is the list it opens).
func TestDocumentBrowseFilters(t *testing.T) {
	h, eng := newDocumentHandler(t)
	file := func(channel, title string, tags []string) {
		if _, err := eng.FileDocument(engine.Document{
			Channel: channel, Title: title, Text: "body of " + title, Tags: tags,
		}); err != nil {
			t.Fatal(err)
		}
	}
	file("agent", "agent noise", nil)
	file("import", "religious notes", []string{"宗教/聖經"})
	file("upload", "tech book", []string{"技術"})

	list := func(query string) int {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/documents?limit=50"+query, nil)
		rec := httptest.NewRecorder()
		h.handleDocuments(rec, req)
		if rec.Code != 200 {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var resp struct {
			Total int `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp.Total
	}
	if got := list("&exclude=agent"); got != 2 {
		t.Errorf("exclude=agent: got %d, want 2", got)
	}
	if got := list(""); got != 3 {
		t.Errorf("no filter: got %d, want 3", got)
	}
	// An explicit channel pick is deliberate: exclusion does not apply.
	if got := list("&channel=agent"); got != 1 {
		t.Errorf("channel=agent: got %d, want 1", got)
	}
	// Prefix-aware tag filter: the parent catches the subtree document.
	if got := list("&tags=" + url.QueryEscape("宗教")); got != 1 {
		t.Errorf("tag 宗教: got %d, want 1", got)
	}
	if got := list("&tags=" + url.QueryEscape("技術")); got != 1 {
		t.Errorf("tag 技術: got %d, want 1", got)
	}
	if got := list("&tags=" + url.QueryEscape("無")); got != 0 {
		t.Errorf("unknown tag: got %d, want 0", got)
	}
}

// Facets count a document toward every prefix of its tags, so the browse tree
// shows usable totals at each level.
func TestDocumentFacetsPrefixClosure(t *testing.T) {
	h, eng := newDocumentHandler(t)
	if _, err := eng.FileDocument(engine.Document{
		Channel: "upload", Title: "book a", Text: "first book body", Tags: []string{"宗教/聖經"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.FileDocument(engine.Document{
		Channel: "upload", Title: "book b", Text: "second book body", Tags: []string{"宗教"},
	}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/documents/facets", nil)
	rec := httptest.NewRecorder()
	h.handleDocFacets(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Tags     []engine.DocFacet `json:"tags"`
		Channels []engine.DocFacet `json:"channels"`
		Total    int               `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Total != 2 {
		t.Errorf("total = %d, want 2", resp.Total)
	}
	counts := map[string]int{}
	for _, tf := range resp.Tags {
		counts[tf.Name] = tf.Count
	}
	if counts["宗教"] != 2 {
		t.Errorf("宗教 count = %d, want 2 (both documents)", counts["宗教"])
	}
	if counts["宗教/聖經"] != 1 {
		t.Errorf("宗教/聖經 count = %d, want 1", counts["宗教/聖經"])
	}
}

// Retagging rewrites the front-matter and appends a ledger row; the listing
// must show the new tags right away.
func TestDocumentRetag(t *testing.T) {
	h, eng := newDocumentHandler(t)
	f, err := eng.FileDocument(engine.Document{
		Channel: "upload", Title: "a book", Text: "the book body",
	})
	if err != nil {
		t.Fatal(err)
	}
	body := `{"path":` + strconv.Quote(f.Rel) + `,"tags":["書籍","宗教/聖經","書籍"]}`
	req := httptest.NewRequest("POST", "/api/documents/tags", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.handleDocTags(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Tags []string `json:"tags"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	// Duplicates collapse; order is preserved.
	if len(out.Tags) != 2 || out.Tags[0] != "書籍" || out.Tags[1] != "宗教/聖經" {
		t.Errorf("tags = %v, want [書籍 宗教/聖經]", out.Tags)
	}
	// The ledger row carries them.
	entries := eng.ListDocuments("", 10)
	found := false
	for _, e := range entries {
		if e.Path == f.Rel && len(e.Tags) == 2 {
			found = true
		}
	}
	if !found {
		t.Errorf("ledger does not show the new tags for %s", f.Rel)
	}
	// The file on disk carries them in its front-matter.
	raw, err := os.ReadFile(filepath.Join(eng.DocumentsDir(), filepath.FromSlash(f.Rel)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "宗教/聖經") {
		t.Errorf("front-matter lacks the new tag:\n%s", string(raw[:min(200, len(raw))]))
	}
}

// An upload can carry tags: they land in the front-matter and the ledger row.
func TestDocumentUploadCarriesTags(t *testing.T) {
	h, _ := newDocumentHandler(t)
	var buf strings.Builder
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "note.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte("a tagged note")); err != nil {
		t.Fatal(err)
	}
	if err := mw.WriteField("tags", "書籍, #宗教/哲學 ,"); err != nil {
		t.Fatal(err)
	}
	mw.Close()
	req := httptest.NewRequest("POST", "/api/documents/upload", strings.NewReader(buf.String()))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.handleDocumentUpload(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(h.eng.DocumentsDir(), filepath.FromSlash(resp.Path)))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, "書籍") || !strings.Contains(text, "宗教/哲學") {
		t.Errorf("front-matter lacks the upload tags:\n%s", text[:min(300, len(text))])
	}
	// The leading '#' is stripped for storage uniformity.
	if strings.Contains(text, "#宗教") {
		t.Errorf("the '#' prefix should be stripped:\n%s", text[:min(300, len(text))])
	}
}
