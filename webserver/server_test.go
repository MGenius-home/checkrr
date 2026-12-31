package webserver

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aetaric/checkrr/check"
	"github.com/aetaric/checkrr/events"
	"github.com/aetaric/checkrr/progress"
	"github.com/aetaric/checkrr/store"
	"github.com/knadh/koanf/v2"
)

func setupTestServer(t *testing.T, mediaDir string) (*Webserver, http.Handler, *store.Store) {
	t.Helper()
	st, _, err := store.Open(filepath.Join(t.TempDir(), "checkrr.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	bus := events.NewBus()
	tracker := progress.NewTracker(true)

	full := koanf.New(".")
	_ = full.Set("checkrr.readonly", true)
	_ = full.Set("checkrr.checkpath", []string{mediaDir})
	_ = full.Set("checkrr.ffprobe", true)
	_ = full.Set("arr.enabled", false)
	_ = full.Set("webserver.apikey", "secret-full")
	_ = full.Set("webserver.apikey_readonly", "secret-ro")
	_ = full.Set("webserver.auth.bypasscidrs", []string{"10.9.8.0/24"})
	_ = full.Set("webserver.mcp.enabled", true)
	_ = full.Set("webserver.mcp.allowwrite", true)

	c := &check.Checkrr{
		Store:      st,
		Progress:   tracker,
		Bus:        bus,
		FullConfig: full,
	}
	c.FromConfig(full.Cut("checkrr"))

	w := New(Deps{
		Store:      st,
		Checkrr:    c,
		Progress:   tracker,
		Bus:        bus,
		FullConfig: full,
		WebConfig:  full.Cut("webserver"),
		Version:    "test-1.0",
		StartedAt:  time.Now().UTC(),
	})
	return w, w.BuildRouter(), st
}

func doReq(h http.Handler, method, target string, body string, headers map[string]string) *httptest.ResponseRecorder {
	var r *bytes.Reader
	if body != "" {
		r = bytes.NewReader([]byte(body))
	} else {
		r = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestAuthHealthLegacyAndETag(t *testing.T) {
	_, router, st := setupTestServer(t, t.TempDir())

	// Public health check works without key.
	rr := doReq(router, "GET", "/api/v1/health", "", nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"readonly":true`) {
		t.Fatalf("health unexpected: %d %s", rr.Code, rr.Body.String())
	}

	// Unauthenticated requests blocked on both /api/v1 and legacy /api.
	if rr := doReq(router, "GET", "/api/v1/summary", "", nil); rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/v1/summary, got %d", rr.Code)
	}
	if rr := doReq(router, "GET", "/api/stats/current", "", nil); rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on legacy /api/stats/current, got %d", rr.Code)
	}

	// Read-only key allows GET, forbids POST.
	if rr := doReq(router, "GET", "/api/v1/summary", "", map[string]string{"X-Api-Key": "secret-ro"}); rr.Code != http.StatusOK {
		t.Fatalf("expected 200 with ro key, got %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(router, "POST", "/api/v1/scans", "", map[string]string{"X-Api-Key": "secret-ro"}); rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on write with ro key, got %d", rr.Code)
	}

	// Bearer token also works.
	if rr := doReq(router, "GET", "/api/v1/summary", "", map[string]string{"Authorization": "Bearer secret-full"}); rr.Code != http.StatusOK {
		t.Fatalf("expected 200 with bearer full key, got %d", rr.Code)
	}

	// Explicit bypass CIDR skips API key.
	req := httptest.NewRequest("GET", "/api/v1/summary", nil)
	req.RemoteAddr = "10.9.8.42:12345"
	rr = httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 from bypass CIDR, got %d", rr.Code)
	}

	// Retired legacy mutations return 410 Gone.
	if rr := doReq(router, "POST", "/api/run", "", map[string]string{"X-Api-Key": "secret-full"}); rr.Code != http.StatusGone {
		t.Fatalf("expected 410 on legacy POST /api/run, got %d", rr.Code)
	}
	if rr := doReq(router, "POST", "/api/files/bad", "[]", map[string]string{"X-Api-Key": "secret-full"}); rr.Code != http.StatusGone {
		t.Fatalf("expected 410 on legacy POST /api/files/bad, got %d", rr.Code)
	}

	// ETag / 304 on /api/v1/status.
	rr1 := doReq(router, "GET", "/api/v1/status", "", map[string]string{"X-Api-Key": "secret-ro"})
	etag := rr1.Header().Get("ETag")
	if rr1.Code != http.StatusOK || etag == "" {
		t.Fatalf("expected 200 with ETag, got %d %q", rr1.Code, etag)
	}
	rr2 := doReq(router, "GET", "/api/v1/status", "", map[string]string{"X-Api-Key": "secret-ro", "If-None-Match": etag})
	if rr2.Code != http.StatusNotModified {
		t.Fatalf("expected 304 with matching ETag, got %d", rr2.Code)
	}

	// Out-of-range event cursor returns 410 Gone.
	if rr := doReq(router, "GET", "/api/v1/events?since=999", "", map[string]string{"X-Api-Key": "secret-ro"}); rr.Code != http.StatusGone {
		t.Fatalf("expected 410 on expired cursor, got %d %s", rr.Code, rr.Body.String())
	}
	_, _ = st.AppendEvent("run.finished", "r1", map[string]any{"ok": true})
	if rr := doReq(router, "GET", "/api/v1/events?since=0", "", map[string]string{"X-Api-Key": "secret-ro"}); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "run.finished") {
		t.Fatalf("expected event list, got %d %s", rr.Code, rr.Body.String())
	}
}

func TestFindingsScansMCPMetricsAndSPA(t *testing.T) {
	mediaDir := t.TempDir()
	_, router, st := setupTestServer(t, mediaDir)
	fullHdr := map[string]string{"X-Api-Key": "secret-full"}
	roHdr := map[string]string{"X-Api-Key": "secret-ro"}

	// Seed a finding.
	_, f, err := st.UpsertFinding(store.Finding{
		Path:     filepath.Join(mediaDir, "bad.mkv"),
		Root:     mediaDir,
		Category: store.FindingCategoryCorrupt,
		Summary:  "invalid data",
		Details:  "full ffmpeg stderr",
	})
	if err != nil {
		t.Fatal(err)
	}

	// List, get, patch, delete finding.
	if rr := doReq(router, "GET", "/api/v1/findings?status=open&category=corrupt", "", roHdr); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), f.ID) {
		t.Fatalf("list findings unexpected: %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(router, "PATCH", "/api/v1/findings/"+f.ID, `{"status":"ignored"}`, fullHdr); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"status":"ignored"`) {
		t.Fatalf("patch finding unexpected: %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(router, "DELETE", "/api/v1/findings/"+f.ID, "", fullHdr); rr.Code != http.StatusOK {
		t.Fatalf("delete finding unexpected: %d %s", rr.Code, rr.Body.String())
	}

	// Prune-missing endpoint: 403 on readonly key, 200 on full key resolving missing file.
	_ = os.WriteFile(filepath.Join(mediaDir, "keep.mkv"), []byte("ok"), 0o644)
	_, mf, err := st.UpsertFinding(store.Finding{
		Path:     filepath.Join(mediaDir, "gone.rmvb"),
		Root:     mediaDir,
		Category: store.FindingCategoryCorrupt,
		Summary:  "invalid stream",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rr := doReq(router, "POST", "/api/v1/findings/prune-missing", "", roHdr); rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on prune-missing with ro key, got %d", rr.Code)
	}
	pruneRR := doReq(router, "POST", "/api/v1/findings/prune-missing", "", fullHdr)
	if pruneRR.Code != http.StatusOK || !strings.Contains(pruneRR.Body.String(), `"resolvedCount":1`) || !strings.Contains(pruneRR.Body.String(), mf.ID) {
		t.Fatalf("prune-missing unexpected: %d %s", pruneRR.Code, pruneRR.Body.String())
	}

	// Scoped scan rejects outside paths.
	outside := filepath.Join(t.TempDir(), "x.mkv")
	_ = os.WriteFile(outside, []byte("x"), 0o644)
	body, _ := json.Marshal(map[string]any{"paths": []string{outside}})
	if rr := doReq(router, "POST", "/api/v1/scans", string(body), fullHdr); rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for outside path, got %d %s", rr.Code, rr.Body.String())
	}

	// MCP initialize + tools/list gating by API key role.
	initRR := doReq(router, "POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`, roHdr)
	if initRR.Code != http.StatusOK || !strings.Contains(initRR.Body.String(), mcpProtocolVersion) {
		t.Fatalf("mcp init unexpected: %d %s", initRR.Code, initRR.Body.String())
	}
	roTools := doReq(router, "POST", "/mcp", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, roHdr)
	if strings.Contains(roTools.Body.String(), `"start_scan"`) {
		t.Fatalf("readonly key must not see start_scan in MCP tools/list")
	}
	fullTools := doReq(router, "POST", "/mcp", `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`, fullHdr)
	if !strings.Contains(fullTools.Body.String(), `"start_scan"`) {
		t.Fatalf("full key should see start_scan in MCP tools/list")
	}
	roCallWrite := doReq(router, "POST", "/mcp", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"start_scan","arguments":{}}}`, roHdr)
	if !strings.Contains(roCallWrite.Body.String(), "-32001") {
		t.Fatalf("expected -32001 when readonly key invokes write tool: %s", roCallWrite.Body.String())
	}
	roCallSummary := doReq(router, "POST", "/mcp", `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_summary","arguments":{}}}`, roHdr)
	if roCallSummary.Code != http.StatusOK || !strings.Contains(roCallSummary.Body.String(), "headline") {
		t.Fatalf("mcp get_summary unexpected: %d %s", roCallSummary.Code, roCallSummary.Body.String())
	}

	// Metrics endpoint.
	mRR := doReq(router, "GET", "/metrics", "", roHdr)
	if mRR.Code != http.StatusOK || !strings.Contains(mRR.Body.String(), "checkrr_scan_running") {
		t.Fatalf("metrics unexpected: %d %s", mRR.Code, mRR.Body.String())
	}

	// Embedded SPA served on root.
	spaRR := doReq(router, "GET", "/", "", nil)
	if spaRR.Code != http.StatusOK || !strings.Contains(strings.ToLower(spaRR.Body.String()), "<!doctype html>") {
		t.Fatalf("SPA unexpected: %d %s", spaRR.Code, spaRR.Body.String())
	}
}
