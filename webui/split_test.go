package webui

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The split endpoint splits an oversized vault document in place and, with a
// collection, queues one index job per part. Within-threshold files are left
// alone.
func TestDocumentSplitEndpoint(t *testing.T) {
	h, eng := newDocumentHandler(t)
	docsDir := eng.DocumentsDir()

	// Within threshold: nothing splits.
	smallRel := "small.txt"
	if err := os.WriteFile(filepath.Join(docsDir, smallRel), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/documents/split", strings.NewReader(`{"path":"`+smallRel+`"}`))
	req.Header.Set("Content-Type", "application/json")
	h.handleDocumentSplit(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var smallResp struct {
		Split bool `json:"split"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &smallResp); err != nil {
		t.Fatal(err)
	}
	if smallResp.Split {
		t.Error("within-threshold document must not split")
	}

	// Over the 10MB default threshold: two parts, no collection → no jobs.
	bigRel := "big.txt"
	big := strings.Repeat("a", (10<<20)+1)
	if err := os.WriteFile(filepath.Join(docsDir, bigRel), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/documents/split", strings.NewReader(`{"path":"`+bigRel+`"}`))
	req.Header.Set("Content-Type", "application/json")
	h.handleDocumentSplit(rec, req)
	if rec.Code != 202 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Split    bool           `json:"split"`
		Parts    int            `json:"parts"`
		Manifest engineSplitMan `json:"manifest"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Split || resp.Parts != 2 {
		t.Fatalf("expected 2 parts, got %+v", resp)
	}
	if resp.Manifest.Original != bigRel || len(resp.Manifest.Parts) != 2 {
		t.Fatalf("manifest wrong: %+v", resp.Manifest)
	}
	// Parts and manifest exist on disk; the original is kept whole.
	for _, p := range resp.Manifest.Parts {
		if _, err := os.Stat(filepath.Join(docsDir, p.Rel)); err != nil {
			t.Errorf("part %s missing on disk: %v", p.Rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(docsDir, bigRel+".parts", "manifest.json")); err != nil {
		t.Errorf("manifest missing on disk: %v", err)
	}
	if st, err := os.Stat(filepath.Join(docsDir, bigRel)); err != nil || st.Size() != int64(len(big)) {
		t.Errorf("original must stay whole: %v", err)
	}
}

// Opening a split original in the reader must answer with the part manifest,
// not an empty body; opening a part returns that part's text.
func TestDocumentRawSplitOriginalAndPart(t *testing.T) {
	h, eng := newDocumentHandler(t)
	docsDir := eng.DocumentsDir()

	bigRel := "big.txt"
	big := strings.Repeat("alpha\n", (10<<20)/6+1)
	if err := os.WriteFile(filepath.Join(docsDir, bigRel), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	man, err := eng.SplitLargeDocument(bigRel)
	if err != nil || man == nil || len(man.Parts) < 2 {
		t.Fatalf("split failed: man=%+v err=%v", man, err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/documents/raw?path="+bigRel, nil)
	h.handleDocumentRaw(rec, req)
	if rec.Code != 200 {
		t.Fatalf("raw original status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Body  string `json:"body"`
		Split *struct {
			Parts []struct {
				File string `json:"file"`
				Rel  string `json:"rel"`
			} `json:"parts"`
		} `json:"split"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Split == nil || len(resp.Split.Parts) != len(man.Parts) {
		t.Fatalf("expected split manifest with %d parts, got %+v", len(man.Parts), resp.Split)
	}
	if resp.Body == "" || !strings.Contains(resp.Body, man.Parts[0].Rel) {
		t.Fatalf("split original body should list parts, got %q", resp.Body)
	}

	partRel := man.Parts[0].Rel
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/documents/raw?path="+partRel, nil)
	h.handleDocumentRaw(rec, req)
	if rec.Code != 200 {
		t.Fatalf("raw part status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var partResp struct {
		Body  string          `json:"body"`
		Split json.RawMessage `json:"split"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &partResp); err != nil {
		t.Fatal(err)
	}
	if partResp.Body == "" || !strings.Contains(partResp.Body, "alpha") {
		t.Fatalf("part body missing content")
	}
	if len(partResp.Split) != 0 {
		t.Fatalf("a part must not carry a split manifest, got %s", partResp.Split)
	}
}

// engineSplitMan mirrors engine.SplitManifest for JSON decoding in tests.
type engineSplitMan = struct {
	Original string `json:"original"`
	Parts    []struct {
		File  string `json:"file"`
		Rel   string `json:"rel"`
		Bytes int64  `json:"bytes"`
	} `json:"parts"`
}
