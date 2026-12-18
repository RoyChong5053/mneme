package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RoyChong5053/mneme/engine"
	"github.com/RoyChong5053/mneme/settings"
)

// The dashboard's CSS and JS live in static/ and are served from the binary.
// They are separate requests now, so a broken reference would leave the page
// unstyled and inert rather than failing loudly: assert both are reachable and
// that the page actually asks for them.
func TestServesStaticAssets(t *testing.T) {
	h := &Handler{}
	mux := h.Routes()

	for _, tc := range []struct{ path, wantType string }{
		{"/static/app.css", "text/css"},
		{"/static/app.js", "text/javascript"},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", tc.path, rec.Code)
			continue
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, tc.wantType) {
			t.Errorf("GET %s Content-Type = %q, want prefix %q", tc.path, ct, tc.wantType)
		}
		if rec.Body.Len() == 0 {
			t.Errorf("GET %s returned an empty body", tc.path)
		}
		// Baked into the executable: the browser must revalidate every load,
		// otherwise an upgrade keeps rendering the previous UI.
		if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
			t.Errorf("GET %s Cache-Control = %q, want no-cache", tc.path, got)
		}
	}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	body := rec.Body.String()
	for _, want := range []string{`href="/static/app.css"`, `src="/static/app.js"`} {
		if !strings.Contains(body, want) {
			t.Errorf("index page does not reference %s", want)
		}
	}
	// Everything used to be inline; a leftover block would shadow the files.
	if strings.Contains(body, "<style>") || strings.Contains(body, "<script>") {
		t.Error("index page still carries an inline <style> or <script> block")
	}
}

// The unsaved-settings bar spans every settings tab, so it must live outside
// the page sections, and the input listeners must target the real page id
// (the old #sec-* ids silently disabled the bar and the unload warning).
func TestUnsavedSettingsBarIsGlobalAndWired(t *testing.T) {
	html, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	js, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	page := string(html)
	if !strings.Contains(page, `id="savebar"`) {
		t.Fatal("index.html is missing #savebar")
	}
	if strings.Index(page, `id="savebar"`) < strings.Index(page, "</main>") {
		t.Error("#savebar must sit outside <main> so it is not hidden with a single page section")
	}
	script := string(js)
	if strings.Contains(script, "#sec-retrieval") || strings.Contains(script, "#sec-websearch") {
		t.Error("app.js still listens for removed #sec-* page ids")
	}
	if !strings.Contains(script, "#page-settings") {
		t.Error("app.js does not listen to #page-settings")
	}
	for _, gone := range []string{"#page-retrieval", "#page-websearch"} {
		if strings.Contains(script, gone) {
			t.Errorf("app.js still references removed page %s", gone)
		}
	}
}

// Settings is one page with Retrieval, Web Search and Maintenance tabs, and
// its nav entry sits in the bottom group. Health check and registry backup
// belong in Maintenance rather than the global top bar. The brand (mark +
// name) sits at the top of the sidebar nav, not in a page-top masthead: the
// rail carries the identity and the content column stays pure content.
func TestSettingsPageConsolidatesTools(t *testing.T) {
	raw, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(raw)
	for _, gone := range []string{`id="page-retrieval"`, `id="page-websearch"`, `class="topbar"`} {
		if strings.Contains(page, gone) {
			t.Errorf("index.html still contains %s", gone)
		}
	}
	if !strings.Contains(page, `id="page-settings"`) {
		t.Fatal("index.html is missing #page-settings")
	}
	if !strings.Contains(page, `class="nav-bottom"`) ||
		!strings.Contains(page, `href="#/settings" class="nav-item" data-page="settings"`) {
		t.Error("Settings nav entry is missing from the bottom nav group")
	}
	if !strings.Contains(page, `class="nav-brand"`) {
		t.Error("the brand block is missing from the sidebar nav")
	}
	// The masthead was folded into the sidebar: the page-top title/description
	// must be gone, and the brand must live in the nav (checked above).
	for _, gone := range []string{`class="console-id"`, `class="console-desc"`, `class="console-meta"`} {
		if strings.Contains(page, gone) {
			t.Errorf("index.html still contains %s — the masthead should have folded into the sidebar", gone)
		}
	}
	if !strings.Contains(page, `id="nav-toggle"`) {
		t.Error("the sidebar hide/show toggle is missing")
	}
	if !strings.Contains(page, `id="nav-back"`) {
		t.Error("the mobile nav drawer backdrop is missing")
	}
	// Check health / Backup registry must sit inside the Settings page.
	settings := page[strings.Index(page, `id="page-settings"`):]
	if end := strings.Index(settings, `id="page-jobs"`); end >= 0 {
		settings = settings[:end]
	}
	for _, want := range []string{"refreshHealth()", "backup()", `id="health"`, "Check health", "Backup registry"} {
		if !strings.Contains(settings, want) {
			t.Errorf("settings page is missing %s", want)
		}
	}
	if strings.Count(page, "withBusy(this, () => refreshHealth())") != 1 {
		t.Error("Check health should appear exactly once, inside Settings")
	}
	if strings.Count(page, "onclick=\"backup()\"") != 1 {
		t.Error("Backup registry should appear exactly once, inside Settings")
	}
}

// The static handler must not enumerate the directory: only files we ship are
// reachable, and a bare /static/ is a 404 rather than a listing.
func TestStaticDoesNotListDirectory(t *testing.T) {
	mux := (&Handler{}).Routes()
	for _, path := range []string{"/static/", "/static/app.js/"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, rec.Code)
		}
	}
}

// Saving settings succeeds with warnings for unknown collections: a typo
// fails loudly at search time, never silently widens.
func TestSetSettingsSavesWithWarnings(t *testing.T) {
	dir := t.TempDir()
	cfg := &engine.EngineConfig{
		VectraDir:    filepath.Join(dir, "Vectra"),
		Backend:      engine.BackendVectra,
		DocsDir:      dir,
		RegistryPath: filepath.Join(dir, "collections.json"),
	}
	st := settings.New(filepath.Join(dir, "settings.json"), settings.Settings{
		ActiveBackend:           engine.BackendVectra,
		DefaultCollectionVectra: "global_memory",
	})
	eng, err := engine.NewEngine(cfg, st)
	if err != nil {
		t.Fatalf("engine: %v", err)
	}
	h := New(eng, filepath.Join(dir, "audit.log"), dir, BuildInfo{})

	body := `{"active_backend":"vectra","default_collection_vectra":"gm_vectra"}`
	req := httptest.NewRequest("POST", "/api/settings", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.setSettings(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	got := eng.Settings().Get()
	if got.ActiveBackend != engine.BackendVectra {
		t.Fatalf("active_backend = %q, want vectra", got.ActiveBackend)
	}
	if got.DefaultCollectionVectra != "gm_vectra" {
		t.Fatalf("default_collection_vectra = %q, want gm_vectra", got.DefaultCollectionVectra)
	}
	var resp struct {
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Warnings) == 0 {
		t.Fatal("expected a warning that the default could not be verified")
	}
}

// An invalid active_backend is still a hard 400: that is a real input error,
// not a reachability problem.
func TestSetSettingsRejectsBadActiveBackend(t *testing.T) {
	dir := t.TempDir()
	cfg := &engine.EngineConfig{
		VectraDir:    filepath.Join(dir, "Vectra"),
		Backend:      engine.BackendVectra,
		DocsDir:      dir,
		RegistryPath: filepath.Join(dir, "collections.json"),
	}
	eng, err := engine.NewEngine(cfg, settings.New(filepath.Join(dir, "settings.json"), settings.Settings{}))
	if err != nil {
		t.Fatalf("engine: %v", err)
	}
	h := New(eng, filepath.Join(dir, "audit.log"), dir, BuildInfo{})

	req := httptest.NewRequest("POST", "/api/settings", strings.NewReader(`{"active_backend":"mysql"}`))
	rec := httptest.NewRecorder()
	h.setSettings(rec, req)
	if rec.Code != 400 {
		t.Fatalf("status = %d, want 400, body = %s", rec.Code, rec.Body.String())
	}
}
