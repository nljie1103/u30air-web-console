package main

// Regression tests for the v3.1.0 stability, security and performance fixes.
// Each test names the v3.0.x behaviour it guards against.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

const testAddr = "192.168.0.1:8765"

type testClient struct {
	t      *testing.T
	a      *app
	h      http.Handler
	cookie string
}

func newTestApp(t *testing.T, password string) *testClient {
	t.Helper()
	a := &app{addr: testAddr, state: t.TempDir(), password: password}
	return &testClient{t: t, a: a, h: a.handler()}
}

func (c *testClient) do(method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://"+testAddr+path, strings.NewReader(body))
	if method == "POST" {
		r.Header.Set("X-Desktop-Action", "1")
		r.Header.Set("Content-Type", "application/json")
	}
	if c.cookie != "" {
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: c.cookie})
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	return w
}

func sessionFrom(w *httptest.ResponseRecorder) string {
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookie {
			return c.Value
		}
	}
	return ""
}

// ---- text and versions --------------------------------------------------------

func TestTruncateUTF8NeverSplitsCharacters(t *testing.T) {
	s := strings.Repeat("更新说明", 3000) // 3 bytes per character
	for _, n := range []int{0, 1, 2, 3, 4, 8000, len(s), len(s) + 5} {
		got := truncateUTF8(s, n)
		if !utf8.ValidString(got) || len(got) > n && n < len(s) {
			t.Fatalf("truncate %d: invalid or too long (%d bytes)", n, len(got))
		}
	}
	body, _ := json.Marshal(map[string]any{
		"tag_name": "v3.1.0", "body": strings.Repeat("中", 5000),
		"assets": []map[string]string{{"name": assetName, "browser_download_url": "https://github.com/" + repo + "/releases/download/v3.1.0/" + assetName, "digest": "sha256:" + strings.Repeat("a", 64)}},
	})
	rel, err := parseRelease(body)
	if err != nil || !utf8.ValidString(rel.Notes) || len(rel.Notes) > 8000 {
		t.Fatalf("release notes cut mid-character: %v valid=%v len=%d", err, utf8.ValidString(rel.Notes), len(rel.Notes))
	}
}

func TestVersionHelpersKeepV30Semantics(t *testing.T) {
	cases := []struct {
		v                                 string
		modern, udp, magisk, magiskLegacy bool
	}{
		{"3.0.0", false, false, false, false},
		{"3.0.1", true, false, false, false},
		{"3.0.4", true, true, false, false},
		{"3.0.6", true, true, true, false},
		{"3.0.8", true, true, true, true},
		{"3.1.0", true, true, true, true},
		{"10.0.0", true, true, true, true},
		{"2.9.99", false, false, false, false},
		{"3.0", false, false, false, false},
		{"3.0.x", false, false, false, false},
		{"3.0.-1", false, false, false, false},
	}
	for _, c := range cases {
		if modernService(c.v) != c.modern || udpVersionSupported(c.v) != c.udp ||
			bootMagiskVersionSupported(c.v) != c.magisk || magiskLegacyVersionSupported(c.v) != c.magiskLegacy {
			t.Errorf("version gates changed for %q", c.v)
		}
	}
	if !versionNewer("v3.1.0", "3.0.9") || versionNewer("3.0.9", "3.0.9") || !versionNewer("3.0.10", "3.0.9") || !versionNewer("3.1.0", "dev") {
		t.Fatal("versionNewer")
	}
}

func TestPasswordFileLineEndings(t *testing.T) {
	for in, want := range map[string]string{"a\n": "a", "a\r\n": "a", "a": "a", " a \n": " a ", "a\n\n": "a\n"} {
		if got := readPasswordFile([]byte(in)); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

// ---- sessions and login ----------------------------------------------------------

func TestLogoutRevokesSession(t *testing.T) {
	c := newTestApp(t, "pw")
	login := c.do("POST", "/api/login", `{"password":"pw"}`)
	c.cookie = sessionFrom(login)
	if login.Code != 200 || c.cookie == "" {
		t.Fatal("login", login.Code)
	}
	if w := c.do("GET", "/api/auth/config", ""); w.Code != 200 {
		t.Fatal("session not accepted", w.Code)
	}
	if w := c.do("POST", "/api/logout", ""); w.Code != 200 {
		t.Fatal("logout", w.Code)
	}
	// v3.0.x cookies were stateless HMACs that stayed valid for 24 hours
	// after logout; a copied cookie could be replayed.
	if w := c.do("GET", "/api/auth/config", ""); w.Code != 401 {
		t.Fatal("logged-out cookie still accepted", w.Code)
	}
}

func TestPasswordChangeRevokesOthersButKeepsAdmin(t *testing.T) {
	c := newTestApp(t, "old")
	c.cookie = c.a.cookieValue()
	other := c.a.cookieValue()
	w := c.do("POST", "/api/auth/config", `{"enabled":true,"password":"new"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if c.a.sessions.valid(other, time.Now()) || c.a.sessions.valid(c.cookie, time.Now()) {
		t.Fatal("old sessions survived a password change")
	}
	fresh := sessionFrom(w)
	if fresh == "" || !c.a.sessions.valid(fresh, time.Now()) {
		t.Fatal("the administrator who changed the password was signed out")
	}
}

func TestSessionExpiryAndCapacity(t *testing.T) {
	var s sessionStore
	now := time.Unix(1000, 0)
	token := s.create(now)
	if !s.valid(token, now.Add(sessionTTL-time.Second)) || s.valid(token, now.Add(sessionTTL)) {
		t.Fatal("expiry")
	}
	for i := 0; i < maxSessions*2; i++ {
		s.create(now.Add(time.Duration(i) * time.Second))
	}
	if len(s.items) > maxSessions {
		t.Fatal("session store unbounded", len(s.items))
	}
	for _, bad := range []string{"", "x", "!!!!", strings.Repeat("A", 43)} {
		if s.valid(bad, now) {
			t.Fatal("accepted", bad)
		}
	}
}

func TestLoginLimiterIsPerSourceAndEscalates(t *testing.T) {
	var b loginBudget
	now := time.Unix(100, 0)
	wrong := func() bool { return false }
	for i := 0; i < loginFailuresBefore; i++ {
		if _, limited := b.attempt("attacker", now, wrong); limited {
			t.Fatal("limited too early")
		}
	}
	if _, limited := b.attempt("attacker", now, wrong); !limited {
		t.Fatal("not limited after repeated failures")
	}
	// v3.0.x had a shared budget of 40 failures: one client could lock the
	// administrator out. Other sources must be unaffected.
	for i := 0; i < 50; i++ {
		b.attempt("attacker-"+string(rune('a'+i%26)), now, wrong)
	}
	if ok, limited := b.attempt("admin", now, func() bool { return true }); !ok || limited {
		t.Fatal("administrator blocked by other clients")
	}
	first := b.retryAfter("attacker", now)
	now = now.Add(first)
	for i := 0; i < loginFailuresBefore; i++ {
		b.attempt("attacker", now, wrong)
	}
	if second := b.retryAfter("attacker", now); second <= first {
		t.Fatalf("lockout did not escalate: %v then %v", first, second)
	}
	called := false
	b.attempt("attacker", now, func() bool { called = true; return true })
	if called {
		t.Fatal("password checked while locked")
	}
	if lockDuration(100) != maxLoginLock {
		t.Fatal("lockout not capped")
	}
}

func TestLoginLockoutSendsRetryAfter(t *testing.T) {
	c := newTestApp(t, "pw")
	var w *httptest.ResponseRecorder
	for i := 0; i <= loginFailuresBefore; i++ {
		w = c.do("POST", "/api/login", `{"password":"bad"}`)
	}
	if w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatal(w.Code, w.Header())
	}
}

func TestPasswordCheckIgnoresLength(t *testing.T) {
	a := &app{password: "correct horse"}
	if !a.checkPassword("correct horse") || a.checkPassword("correct") || a.checkPassword("") || a.checkPassword("correct horse!") {
		t.Fatal("password comparison")
	}
}

func TestHTTPSOriginAccepted(t *testing.T) {
	a := &app{addr: testAddr}
	for origin, want := range map[string]bool{"": true, "http://" + testAddr: true, "https://" + testAddr: true, "http://evil": false, "https://" + testAddr + ".evil": false} {
		r := httptest.NewRequest("POST", "http://"+testAddr+"/", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if a.originOK(r) != want {
			t.Errorf("origin %q", origin)
		}
	}
}

// ---- concurrency -------------------------------------------------------------------

func TestConcurrentTapsAreNotRejected(t *testing.T) {
	c := newTestApp(t, "pw")
	c.a.auth.disabled = true
	var calls atomic.Int32
	c.a.run = func(ctx context.Context, exe string, args ...string) (string, error) {
		calls.Add(1)
		time.Sleep(30 * time.Millisecond)
		return "", nil
	}
	var wg sync.WaitGroup
	codes := make([]int, 8)
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i] = c.do("POST", "/api/control", `{"action":"tap","x":10,"y":20}`).Code
		}(i)
	}
	wg.Wait()
	// v3.0.x took the exclusive maintenance lock for every tap, so a second
	// tap during the first failed with 403.
	for i, code := range codes {
		if code != 200 {
			t.Fatalf("tap %d rejected with %d", i, code)
		}
	}
	if calls.Load() != 8 {
		t.Fatal("not every tap was injected", calls.Load())
	}
}

func TestMaintenanceBlocksControlWithClearStatus(t *testing.T) {
	c := newTestApp(t, "pw")
	c.a.auth.disabled = true
	c.a.run = func(context.Context, string, ...string) (string, error) { return "", nil }
	lock, err := acquireMaintenance(c.a.state)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	w := c.do("POST", "/api/control", `{"action":"home"}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "维护") {
		t.Fatal(w.Code, w.Body)
	}
}

func TestSettingsWaitForInFlightInput(t *testing.T) {
	state := t.TempDir()
	shared, err := acquireSharedMaintenance(state)
	if err != nil {
		t.Fatal(err)
	}
	go func() { time.Sleep(150 * time.Millisecond); shared.Close() }()
	lock, err := acquireWriteMaintenanceWait(state, 2*time.Second)
	if err != nil {
		t.Fatal("settings change refused while a tap finished", err)
	}
	lock.Close()
	held, _ := acquireMaintenance(state)
	defer held.Close()
	if _, err := acquireWriteMaintenanceWait(state, 100*time.Millisecond); err == nil {
		t.Fatal("exclusive lock acquired twice")
	}
}

func TestScreenCaptureIsShared(t *testing.T) {
	var c screenCache
	var captures atomic.Int32
	release := make(chan struct{})
	capture := func(context.Context) ([]byte, error) {
		captures.Add(1)
		<-release
		return []byte("frame"), nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if b, err := c.get(context.Background(), capture, time.Now); err != nil || string(b) != "frame" {
				t.Error(b, err)
			}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if captures.Load() != 1 {
		t.Fatal("concurrent viewers caused", captures.Load(), "captures")
	}
	if _, err := c.get(context.Background(), capture, time.Now); err != nil || captures.Load() != 1 {
		t.Fatal("fresh frame not reused")
	}
	c.invalidate()
	if _, err := c.get(context.Background(), capture, time.Now); err != nil || captures.Load() != 2 {
		t.Fatal("frame not refreshed after input")
	}
	failing := func(context.Context) ([]byte, error) { return nil, errors.New("off") }
	c.invalidate()
	if _, err := c.get(context.Background(), failing, time.Now); err == nil {
		t.Fatal("capture error hidden")
	}
}

func TestScreenHandlerUsesSharedCapture(t *testing.T) {
	c := newTestApp(t, "pw")
	c.a.auth.disabled = true
	frame := []byte("\x89PNG\r\n\x1a\nrest-of-image-data")
	c.a.capture = func(context.Context) ([]byte, error) { return frame, nil }
	w := c.do("GET", "/api/screen", "")
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), frame) || w.Header().Get("Content-Type") != "image/png" {
		t.Fatal(w.Code, w.Header())
	}
}

// ---- package manager output -----------------------------------------------------------

func TestPackageManagerOutputWithWarnings(t *testing.T) {
	for out, want := range map[string]bool{
		"Success":                                         true,
		"Performing Streamed Install\nSuccess":            true,
		"WARNING: linker: unused DT entry\nSuccess\n":     true,
		"Failure [INSTALL_FAILED_VERSION_DOWNGRADE]":      false,
		"Failure [DELETE_FAILED_INTERNAL_ERROR]\nSuccess": false,
		"":           false,
		"Successful": false,
	} {
		if pmSucceeded(out) != want {
			t.Errorf("%q", out)
		}
	}
	list, cut, err := parseInstalledApps("WARNING: linker: unsupported flags\npackage:com.example.one\npackage:com.example.two\n")
	if err != nil || cut || len(list) != 2 {
		t.Fatal("a firmware warning discarded the app list", list, err)
	}
	if _, _, err := parseInstalledApps("Error: java.lang.SecurityException: denied"); err == nil {
		t.Fatal("real failure not reported")
	}
}

func TestDevicePropertiesAreCached(t *testing.T) {
	var d deviceProps
	var calls atomic.Int32
	run := func(_ context.Context, _ string, args ...string) (string, error) {
		calls.Add(1)
		return "value-" + args[0] + "\n", nil
	}
	first := d.get(context.Background(), run)
	d.get(context.Background(), run)
	if calls.Load() != 4 || first["model"] != "value-ro.product.model" {
		t.Fatal(calls.Load(), first)
	}
	var partial deviceProps
	empty := func(context.Context, string, ...string) (string, error) { return "", errors.New("boot") }
	partial.get(context.Background(), empty)
	if partial.vals != nil {
		t.Fatal("incomplete properties cached")
	}
}

// ---- releases --------------------------------------------------------------------------

func releaseJSON(version string, withSig bool) []byte {
	base := "https://github.com/" + repo + "/releases/download/v" + version + "/"
	assets := []map[string]string{{"name": assetName, "browser_download_url": base + assetName, "digest": "sha256:" + strings.Repeat("b", 64)}}
	if withSig {
		assets = append(assets, map[string]string{"name": assetName + ".sig", "browser_download_url": base + assetName + ".sig"})
	}
	b, _ := json.Marshal(map[string]any{"tag_name": "v" + version, "body": "notes", "assets": assets})
	return b
}

func TestReleaseCheckIsCachedAndConditional(t *testing.T) {
	var hits, notModified atomic.Int32
	limited := atomic.Bool{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if limited.Load() {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Header.Get("If-None-Match") == `"v1"` {
			notModified.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write(releaseJSON("3.1.1", true))
	}))
	defer srv.Close()
	a := &app{httpClient: srv.Client(), releaseAPI: srv.URL}
	ctx := context.Background()
	rel, _, _, err := a.latestRelease(ctx, releaseCheckTTL)
	if err != nil || rel.Version != "3.1.1" || rel.SigURL == "" {
		t.Fatal(rel, err)
	}
	if _, _, _, err = a.latestRelease(ctx, releaseCheckTTL); err != nil || hits.Load() != 1 {
		t.Fatal("repeated check hit GitHub again", hits.Load(), err)
	}
	if rel, _, _, err = a.latestRelease(ctx, 0); err != nil || rel.Version != "3.1.1" || notModified.Load() != 1 {
		t.Fatal("expired cache did not use a conditional request", notModified.Load(), err)
	}
	limited.Store(true)
	a.releases.fetched = time.Now().Add(-time.Hour)
	rel, _, stale, err := a.latestRelease(ctx, time.Minute)
	if err != nil || !stale || rel.Version != "3.1.1" {
		t.Fatal("rate limit should fall back to the cached release", stale, err)
	}
	if _, _, _, err = (&app{httpClient: srv.Client(), releaseAPI: srv.URL}).latestRelease(ctx, time.Minute); !errors.Is(err, errRateLimited) {
		t.Fatal("rate limit not reported", err)
	}
}

func TestReleaseRejectsForeignSignatureHost(t *testing.T) {
	var data map[string]any
	_ = json.Unmarshal(releaseJSON("3.1.1", true), &data)
	assets := data["assets"].([]any)
	assets[1].(map[string]any)["browser_download_url"] = "https://evil.example/" + assetName + ".sig"
	body, _ := json.Marshal(data)
	if _, err := parseRelease(body); err == nil {
		t.Fatal("signature from another host accepted")
	}
}

func TestReleaseSignatureVerification(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	otherPub, _, _ := ed25519.GenerateKey(nil)
	pkg := []byte("zip bytes")
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, pkg))
	if err := verifyReleaseSignature([]ed25519.PublicKey{otherPub, pub}, pkg, sig+"\n"); err != nil {
		t.Fatal(err)
	}
	if verifyReleaseSignature([]ed25519.PublicKey{otherPub}, pkg, sig) == nil {
		t.Fatal("wrong key accepted")
	}
	if verifyReleaseSignature([]ed25519.PublicKey{pub}, append(pkg, '!'), sig) == nil {
		t.Fatal("tampered package accepted")
	}
	if verifyReleaseSignature([]ed25519.PublicKey{pub}, pkg, "not base64") == nil {
		t.Fatal("malformed signature accepted")
	}
	keys := parseSigningKeys("# comment\n\n" + base64.StdEncoding.EncodeToString(pub) + "\nnot-a-key\n")
	if len(keys) != 1 || !bytes.Equal(keys[0], pub) {
		t.Fatal("key file parsing", keys)
	}
	if len(releaseSigningKeys()) != len(parseSigningKeys(embeddedSigningKeys)) {
		t.Fatal("embedded key file not parsed")
	}
}

func TestVerifiedPackageDownload(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	pkg := bytes.Repeat([]byte("package"), 1000)
	sum := sha256.Sum256(pkg)
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, pkg))
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pkg":
			_, _ = w.Write(pkg)
		case "/sig":
			_, _ = w.Write([]byte(sig))
		case "/bad-sig":
			_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString(make([]byte, 64))))
		}
	}))
	defer srv.Close()
	rel := release{Version: "3.1.1", URL: srv.URL + "/pkg", Digest: "sha256:" + hex.EncodeToString(sum[:]), SigURL: srv.URL + "/sig"}
	a := &app{httpClient: srv.Client(), signingKeys: []ed25519.PublicKey{pub}}
	ctx := context.Background()
	if got, err := a.fetchVerifiedPackage(ctx, rel); err != nil || !bytes.Equal(got, pkg) {
		t.Fatal(err)
	}
	unsigned := rel
	unsigned.SigURL = ""
	if _, err := a.fetchVerifiedPackage(ctx, unsigned); err == nil {
		t.Fatal("unsigned release accepted while keys are configured")
	}
	forged := rel
	forged.SigURL = srv.URL + "/bad-sig"
	if _, err := a.fetchVerifiedPackage(ctx, forged); err == nil {
		t.Fatal("forged signature accepted")
	}
	wrongDigest := rel
	wrongDigest.Digest = "sha256:" + strings.Repeat("0", 64)
	if _, err := a.fetchVerifiedPackage(ctx, wrongDigest); err == nil {
		t.Fatal("digest mismatch accepted")
	}
	// Without configured keys (a fork, or before the key is published) the
	// digest check alone applies, as in v3.0.x.
	digestOnly := &app{httpClient: srv.Client(), signingKeys: []ed25519.PublicKey{}}
	if _, err := digestOnly.fetchVerifiedPackage(ctx, unsigned); err != nil {
		t.Fatal(err)
	}
	// v3.0.x downloaded the package with the 45-second API client, so slow
	// links failed mid-download even though the update allowed 100 seconds.
	api := &app{httpClient: &http.Client{Timeout: 45 * time.Second}}
	if api.packageClient().Timeout != 0 || api.httpClient.Timeout != 45*time.Second {
		t.Fatal("package download must be bounded by its context, not the API timeout")
	}
}

func TestUpdateApplyRefusesUnconfirmedVersion(t *testing.T) {
	c := newTestApp(t, "pw")
	c.a.auth.disabled = true
	c.a.releases = releaseCache{rel: release{Version: "9.9.9"}, have: true, fetched: time.Now()}
	w := c.do("POST", "/api/update/apply", `{"version":"9.9.8"}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "9.9.9") {
		t.Fatal("update installed a version the person did not review", w.Code, w.Body)
	}
	if c.a.updating {
		t.Fatal("updating flag left set")
	}
	if w := c.do("POST", "/api/update/apply", `{"version":"bad;rm"}`); w.Code != 400 {
		t.Fatal(w.Code)
	}
}

// ---- static assets and icons --------------------------------------------------------------

func TestStaticAssetsRevalidate(t *testing.T) {
	c := newTestApp(t, "pw")
	first := c.do("GET", "/assets/app.js", "")
	etag := first.Header().Get("ETag")
	if first.Code != 200 || etag == "" {
		t.Fatal(first.Code, first.Header())
	}
	r := httptest.NewRequest("GET", "http://"+testAddr+"/assets/app.js", nil)
	r.Header.Set("If-None-Match", etag)
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	if w.Code != http.StatusNotModified || w.Body.Len() != 0 {
		t.Fatal(w.Code)
	}
}

func TestIconKeepsAspectRatio(t *testing.T) {
	wide := image.NewNRGBA(image.Rect(0, 0, 400, 100))
	for x := 0; x < 400; x++ {
		for y := 0; y < 100; y++ {
			wide.Pix[(y*400+x)*4+3] = 255
		}
	}
	img, err := png.Decode(bytes.NewReader(iconPNG(wide)))
	if err != nil || img.Bounds().Dx() != iconSize || img.Bounds().Dy() != iconSize {
		t.Fatal(err)
	}
	if _, _, _, a := img.At(iconSize/2, 2).RGBA(); a != 0 {
		t.Fatal("wide icon stretched instead of letterboxed")
	}
	if _, _, _, a := img.At(iconSize/2, iconSize/2).RGBA(); a == 0 {
		t.Fatal("icon content missing")
	}
}

func TestIconDecodeRejectsHugeDimensionsFromHeader(t *testing.T) {
	// A PNG header claiming 60000x60000 pixels: v3.0.x decoded the whole
	// image before checking its size, allocating gigabytes.
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], 60000)
	binary.BigEndian.PutUint32(ihdr[4:], 60000)
	ihdr[8], ihdr[9] = 8, 6
	chunk := append([]byte("IHDR"), ihdr...)
	_ = binary.Write(&b, binary.BigEndian, uint32(len(ihdr)))
	b.Write(chunk)
	_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	if decodeIconBounded(b.Bytes(), false) != nil {
		t.Fatal("oversized icon accepted")
	}
	var small bytes.Buffer
	_ = png.Encode(&small, image.NewNRGBA(image.Rect(0, 0, 48, 48)))
	if decodeIconBounded(small.Bytes(), false) == nil {
		t.Fatal("normal icon rejected")
	}
}

func TestIconlessMetadataIsCached(t *testing.T) {
	var m metadataStore
	state := t.TempDir()
	first := m.get(context.Background(), state, "com.example.noicon")
	if first.HasIcon || first.Label != "com.example.noicon" {
		t.Fatal(first)
	}
	m.mu.Lock()
	_, cached := m.items["com.example.noicon"]
	m.mu.Unlock()
	if !cached {
		t.Fatal("apps without readable icons are looked up again on every refresh")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.get(ctx, state, "com.example.cancelled")
	m.mu.Lock()
	_, cached = m.items["com.example.cancelled"]
	m.mu.Unlock()
	if cached {
		t.Fatal("a cancelled lookup was cached as a fact")
	}
}

func TestDNSFailureIsExplained(t *testing.T) {
	lookup := &url.Error{Op: "Get", URL: "https://api.github.com", Err: &net.OpError{Op: "dial", Err: &net.DNSError{Name: "api.github.com", Server: "[::1]:53", Err: "connection refused"}}}
	missing := filepath.Join(t.TempDir(), "resolv.conf")
	if got := explainNetworkError(lookup, missing).Error(); !strings.Contains(got, "DNS") || !strings.Contains(got, "Windows") {
		t.Fatal("device without a resolver not explained:", got)
	}
	present := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(present, []byte("nameserver 192.0.2.1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := explainNetworkError(lookup, present).Error(); !strings.Contains(got, "api.github.com") || strings.Contains(got, "Windows") {
		t.Fatal(got)
	}
	notFound := &net.DNSError{Name: "example.invalid", Err: "no such host", IsNotFound: true}
	if got := explainNetworkError(notFound, missing).Error(); strings.Contains(got, "Windows") || !strings.Contains(got, "example.invalid") {
		t.Fatal("a reachable resolver that answered NXDOMAIN was reported as missing:", got)
	}
	other := errors.New("tls: bad certificate")
	if explainNetworkError(other, missing) != other {
		t.Fatal("non-DNS errors must pass through unchanged")
	}
}
