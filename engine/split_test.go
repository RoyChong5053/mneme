package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RoyChong5053/mneme/settings"
)

// newSplitTestEngine builds an engine over a temp vault for split tests.
func newSplitTestEngine(t *testing.T, s settings.Settings, chunkSize, overlap int) (*Engine, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := &EngineConfig{
		VectraDir:      filepath.Join(dir, "Vectra"),
		Backend:        BackendVectra,
		DocsDir:        filepath.Join(dir, "docs"),
		DocumentsDir:   filepath.Join(dir, "documents"),
		RegistryPath:   filepath.Join(dir, "collections.json"),
		ChunkSize:      chunkSize,
		OverlapPercent: overlap,
		ChunkStrategy:  "window",
	}
	if err := os.MkdirAll(cfg.DocumentsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	eng, err := NewEngine(cfg, settings.New("", s))
	if err != nil {
		t.Fatal(err)
	}
	return eng, dir
}

// The public path: over the threshold the document is split into parts with
// a manifest; under it, nothing happens.
func TestSplitLargeDocumentPublicPath(t *testing.T) {
	eng, _ := newSplitTestEngine(t, settings.Settings{ActiveBackend: BackendVectra, SplitThresholdMB: 1}, 500, 30)

	// Small file: within threshold, no split.
	small := filepath.Join(eng.DocumentsDir(), "small.txt")
	if err := os.WriteFile(small, []byte("hello vault"), 0o644); err != nil {
		t.Fatal(err)
	}
	man, err := eng.SplitLargeDocument("small.txt")
	if err != nil {
		t.Fatal(err)
	}
	if man != nil {
		t.Fatalf("small file must not split, got manifest %+v", man)
	}
	if _, err := os.Stat(small + ".parts"); !os.IsNotExist(err) {
		t.Fatalf("no .parts dir expected for a small file (stat err = %v)", err)
	}

	// 1MB + 10 bytes: two parts.
	big := strings.Repeat("a", (1<<20)+10)
	bigRel := "big.txt"
	if err := os.WriteFile(filepath.Join(eng.DocumentsDir(), bigRel), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	man, err = eng.SplitLargeDocument(bigRel)
	if err != nil {
		t.Fatal(err)
	}
	if man == nil {
		t.Fatal("oversized file must split")
	}
	if len(man.Parts) != 2 {
		t.Fatalf("parts = %d, want 2", len(man.Parts))
	}
	if man.Original != bigRel || man.ThresholdMB != 1 {
		t.Errorf("manifest identity wrong: %+v", man)
	}
	origSum := sha256.Sum256([]byte(big))
	if man.OriginalSHA256 != hex.EncodeToString(origSum[:]) {
		t.Errorf("original sha256 mismatch")
	}
	// Parts concatenate back to the original and each carries its own hash.
	var joined bytes.Buffer
	for i, p := range man.Parts {
		partAbs, err := eng.DocumentAbsPath(p.Rel)
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(partAbs)
		if err != nil {
			t.Fatal(err)
		}
		joined.Write(data)
		psum := sha256.Sum256(data)
		if p.SHA256 != hex.EncodeToString(psum[:]) || p.Bytes != int64(len(data)) {
			t.Errorf("part %d hash/size mismatch", i+1)
		}
	}
	if joined.String() != big {
		t.Error("parts do not concatenate back to the original")
	}
	// Manifest round-trips from disk.
	onDisk, err := LoadSplitManifest(filepath.Join(eng.DocumentsDir(), bigRel))
	if err != nil || onDisk == nil {
		t.Fatalf("manifest not loadable: %v", err)
	}
	if len(onDisk.Parts) != 2 || onDisk.OriginalSHA256 != man.OriginalSHA256 {
		t.Errorf("on-disk manifest differs: %+v", onDisk)
	}
}

// Parts are line-aligned: every part except the last ends at a newline, and
// re-splitting removes part files that are no longer in the manifest.
func TestSplitDocumentAtLineAlignedAndStaleCleanup(t *testing.T) {
	dir := t.TempDir()
	abs := filepath.Join(dir, "doc.txt")
	// 10 lines of 100 bytes = 1000 bytes; threshold 250 → 4 parts.
	var b bytes.Buffer
	for i := 0; i < 10; i++ {
		b.WriteString(strings.Repeat("x", 99))
		b.WriteByte('\n')
	}
	if err := os.WriteFile(abs, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	// A stale part from an earlier split must be cleaned up.
	partsDir := abs + ".parts"
	if err := os.MkdirAll(partsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(partsDir, "part-099.txt"), []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := &Engine{}
	man, err := eng.splitDocumentAt(abs, "doc.txt", 250)
	if err != nil {
		t.Fatal(err)
	}
	if len(man.Parts) != 4 {
		t.Fatalf("parts = %d, want 4", len(man.Parts))
	}
	// Every part except the last ends at a line boundary, and the parts
	// concatenate back to the original.
	var joined bytes.Buffer
	for i, p := range man.Parts {
		data, err := os.ReadFile(filepath.Join(partsDir, p.File))
		if err != nil {
			t.Fatal(err)
		}
		joined.Write(data)
		if i < len(man.Parts)-1 && (len(data) == 0 || data[len(data)-1] != '\n') {
			t.Errorf("part %d does not end at a line boundary", i+1)
		}
	}
	if joined.String() != b.String() {
		t.Error("parts do not concatenate back to the original")
	}
	if _, err := os.Stat(filepath.Join(partsDir, "part-099.txt")); !os.IsNotExist(err) {
		t.Errorf("stale part survived re-split (err = %v)", err)
	}
	entries, _ := os.ReadDir(partsDir)
	if len(entries) != 5 { // 4 parts + manifest
		t.Errorf("parts dir has %d entries, want 5", len(entries))
	}
}

// A file with no newline after the mark is hard-cut: bounded parts even for
// one giant line.
func TestSplitBytesHardCutWithoutNewline(t *testing.T) {
	data := []byte(strings.Repeat("z", 2500))
	parts := splitBytes(data, 1000)
	if len(parts) != 3 {
		t.Fatalf("parts = %d, want 3", len(parts))
	}
	for i, p := range parts[:2] {
		if int64(len(p)) != 1000 {
			t.Errorf("part %d = %d bytes, want exact hard cut at 1000", i+1, len(p))
		}
	}
	var joined bytes.Buffer
	for _, p := range parts {
		joined.Write(p)
	}
	if string(joined.Bytes()) != string(data) {
		t.Error("hard-cut parts do not concatenate back")
	}
}

// A source over the chunk cap fails loudly before any embedding happens.
func TestIndexRejectsSourcesOverChunkCap(t *testing.T) {
	// chunk_size 100, no overlap → ~35k chunks for 3.5MB.
	eng, _ := newSplitTestEngine(t, settings.Settings{ActiveBackend: BackendVectra}, 100, 0)
	src := filepath.Join(eng.DocumentsDir(), "giant.txt")
	if err := os.WriteFile(src, []byte(strings.Repeat("a", 3_500_000)), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := eng.IndexDocument(src, "capcol", nil)
	if err == nil {
		t.Fatal("expected the per-source chunk cap to reject this source")
	}
	if !strings.Contains(err.Error(), "per-source cap") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// A part is never split again: line-aligned parts sit marginally over the
// threshold, and nesting splits would fragment recall.
func TestSplitRefusesParts(t *testing.T) {
	eng, _ := newSplitTestEngine(t, settings.Settings{ActiveBackend: BackendVectra, SplitThresholdMB: 1}, 500, 30)
	rel := "big.txt.parts/part-001.txt"
	if err := os.MkdirAll(filepath.Join(eng.DocumentsDir(), "big.txt.parts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(eng.DocumentsDir(), rel), []byte(strings.Repeat("a", (1<<20)+10)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SplitLargeDocument(rel); err == nil || !strings.Contains(err.Error(), "already a part") {
		t.Fatalf("expected a refusal to split a part, got %v", err)
	}
}
