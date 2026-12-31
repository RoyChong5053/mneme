package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Giant documents are the one input that can exhaust a small server: a
// 60MB text becomes ~130k chunks, every chunk is embedded and upserted into
// one source whose index.json is rewritten wholesale per batch. Instead of
// ingesting them as one source, oversized files are split into parts at
// ingest time; each part is an ordinary document with its own index job, so
// a failure retries one part and progress is visible per part.
//
// The split is line-aligned: a part ends at the first newline after the
// threshold mark. A file with no newline after the mark (one giant line) is
// hard-cut at the mark instead — bounded parts beat unbounded ones.
//
// Layout, next to the original (which is kept intact for download and
// provenance):
//
//	<name>.parts/part-001.txt … part-NNN.txt
//	<name>.parts/manifest.json
//
// The manifest records the original's sha256 and every part, and drives
// cleanup of stale part files on re-split.

const (
	// splitManifestName is the manifest file inside a .parts directory.
	splitManifestName = "manifest.json"
	// defaultSplitThresholdMB is the size above which a document is split.
	// A settings value <= 0 falls back to it.
	defaultSplitThresholdMB = 10
	// maxChunksPerSource is the hard cap on chunks for a single source. One
	// 10MB part stays under it (ASCII worst case ~21k chunks); anything above
	// the cap is a chunking-option mistake (tiny chunk_size) or a legacy
	// unsplit source, and fails loudly instead of eating the server.
	maxChunksPerSource = 30000
)

// SplitPart is one indexed piece of a split document.
type SplitPart struct {
	File   string `json:"file"`   // file name inside the .parts dir, e.g. part-001.txt
	Rel    string `json:"rel"`    // vault-relative path (slash-separated)
	Bytes  int64  `json:"bytes"`  // size of the part file
	SHA256 string `json:"sha256"` // sha256 of the part's bytes
}

// SplitManifest describes how one original document was split. It lives at
// <original>.parts/manifest.json and is the source of truth for part cleanup.
type SplitManifest struct {
	Original       string      `json:"original"`        // vault-relative path of the original
	OriginalSHA256 string      `json:"original_sha256"` // sha256 of the original's bytes
	OriginalBytes  int64       `json:"original_bytes"`
	ThresholdMB    int         `json:"threshold_mb"`
	CreatedAt      string      `json:"created_at"`
	Parts          []SplitPart `json:"parts"`
}

// SplitThresholdBytes returns the configured ingest split threshold.
func (e *Engine) SplitThresholdBytes() int64 {
	mb := e.settings.Get().SplitThresholdMB
	if mb <= 0 {
		mb = defaultSplitThresholdMB
	}
	return int64(mb) << 20
}

// LoadSplitManifest reads the manifest next to abs, if one exists. A missing
// or unreadable manifest is reported as (nil, nil): the file is simply not
// split (or its manifest was lost, which the caller treats as unsplit).
func LoadSplitManifest(abs string) (*SplitManifest, error) {
	data, err := os.ReadFile(filepath.Join(abs+".parts", splitManifestName))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var man SplitManifest
	if err := json.Unmarshal(data, &man); err != nil {
		return nil, fmt.Errorf("parse split manifest: %w", err)
	}
	return &man, nil
}

// SplitLargeDocument splits the vault document at rel into threshold-sized
// parts when it is larger than the split threshold; files within the
// threshold are left alone and (nil, nil) is returned. The original file is
// kept; parts land in <rel>.parts/ with a manifest.
//
// A part is never split again: line-aligned parts sit marginally over the
// threshold (they end at the first newline after the mark), and splitting a
// part would nest .parts directories and fragment recall.
func (e *Engine) SplitLargeDocument(rel string) (*SplitManifest, error) {
	if strings.Contains(rel, ".parts/") {
		return nil, fmt.Errorf("%s is already a part of a split document — index it as-is, do not split it again", rel)
	}
	abs, err := e.docAbsolutePath(rel)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if st.Size() <= e.SplitThresholdBytes() {
		return nil, nil
	}
	return e.splitDocumentAt(abs, filepath.ToSlash(rel), e.SplitThresholdBytes())
}

// splitDocumentAt writes the parts of abs under abs+".parts" and returns the
// manifest. rel is the document's vault-relative path (slashes), recorded in
// the manifest so parts are addressable from the vault root.
func (e *Engine) splitDocumentAt(abs, rel string, threshold int64) (*SplitManifest, error) {
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("read document for split: %w", err)
	}
	partsDir := abs + ".parts"
	if err := os.MkdirAll(partsDir, 0o755); err != nil {
		return nil, fmt.Errorf("create parts dir: %w", err)
	}

	origSum := sha256.Sum256(data)
	man := &SplitManifest{
		Original:       rel,
		OriginalSHA256: hex.EncodeToString(origSum[:]),
		OriginalBytes:  int64(len(data)),
		ThresholdMB:    int(threshold >> 20),
		CreatedAt:      time.Now().UTC().Format(time.RFC3339),
	}

	// Write every part first, then the manifest, then clean up: a crash
	// midway leaves a superset of part files (harmless, re-split replaces
	// them), never a manifest pointing at missing parts.
	for i, part := range splitBytes(data, threshold) {
		name := fmt.Sprintf("part-%03d.txt", i+1)
		if err := writeFileAtomic(filepath.Join(partsDir, name), part); err != nil {
			return nil, fmt.Errorf("write %s: %w", name, err)
		}
		psum := sha256.Sum256(part)
		man.Parts = append(man.Parts, SplitPart{
			File:   name,
			Rel:    rel + ".parts/" + name,
			Bytes:  int64(len(part)),
			SHA256: hex.EncodeToString(psum[:]),
		})
	}
	manData, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomic(filepath.Join(partsDir, splitManifestName), manData); err != nil {
		return nil, fmt.Errorf("write manifest: %w", err)
	}

	// Manifest-driven cleanup: part files from an earlier split that are no
	// longer in the manifest are stale (the content shifted across parts).
	keep := make(map[string]bool, len(man.Parts))
	for _, p := range man.Parts {
		keep[p.File] = true
	}
	if entries, err := os.ReadDir(partsDir); err == nil {
		for _, ent := range entries {
			name := ent.Name()
			if !strings.HasPrefix(name, "part-") || !strings.HasSuffix(name, ".txt") || keep[name] {
				continue
			}
			if err := os.Remove(filepath.Join(partsDir, name)); err != nil {
				return nil, fmt.Errorf("remove stale part %s: %w", name, err)
			}
		}
	}
	return man, nil
}

// splitBytes cuts data into pieces of at most threshold bytes, line-aligned:
// each piece ends at the first newline at or after the mark. When no newline
// exists after the mark the piece is hard-cut at the mark (a single-line
// file must still produce bounded parts).
func splitBytes(data []byte, threshold int64) [][]byte {
	if threshold <= 0 {
		threshold = int64(defaultSplitThresholdMB) << 20
	}
	n := int64(len(data))
	var parts [][]byte
	var start int64
	for n-start > threshold {
		mark := start + threshold
		cut := int64(-1)
		for i := mark; i < n; i++ {
			if data[i] == '\n' {
				cut = i + 1 // newline belongs to the ending part
				break
			}
		}
		if cut == -1 {
			cut = mark // hard cut: no line ending anywhere after the mark
		}
		parts = append(parts, data[start:cut])
		start = cut
	}
	parts = append(parts, data[start:])
	return parts
}

// HumanBytes formats a byte count for dashboard/tool output.
func HumanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1fGB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fKB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%dB", n)
	}
}
