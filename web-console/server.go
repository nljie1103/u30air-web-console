package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	sessionCookie  = "awd-session"
	msgMaintenance = "设备正在维护，请稍后重试"
)

type app struct {
	addr       string
	state      string
	password   string // legacy password.txt value, used until auth.json holds one
	httpClient *http.Client
	updater    sync.Mutex
	updating   bool
	metadata   metadataStore
	auth       authState
	apk        apkState
	login      loginBudget
	sessions   sessionStore
	releases   releaseCache
	screen     screenCache
	props      deviceProps
	inputMu    sync.Mutex // input injections run one at a time, in arrival order

	// Test seams; zero values mean the real implementation.
	run         androidCommand
	capture     func(context.Context) ([]byte, error)
	releaseAPI  string
	signingKeys []ed25519.PublicKey
}

func (a *app) runner() androidCommand {
	if a.run != nil {
		return a.run
	}
	return runWith
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		log.Fatal(err)
	}
	return b
}

func passwordAt(state string) string {
	if err := os.MkdirAll(state, 0700); err != nil {
		log.Fatal(err)
	}
	path := filepath.Join(state, "password.txt")
	b, err := os.ReadFile(path)
	if err == nil {
		// No password length/complexity rule: simple user-selected passwords
		// are allowed, including one-character passwords.
		p := readPasswordFile(b)
		if p == "" {
			log.Fatal("password file is empty")
		}
		_ = os.Chmod(path, 0600)
		return p
	}
	if !errors.Is(err, os.ErrNotExist) {
		log.Fatal(err)
	}
	p := hex.EncodeToString(randomBytes(16))
	// O_EXCL prevents accidental replacement during concurrent starts.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return passwordAt(state)
	}
	if err != nil {
		log.Fatal(err)
	}
	if _, err = f.WriteString(p + "\n"); err != nil {
		f.Close()
		log.Fatal(err)
	}
	if err = f.Close(); err != nil {
		log.Fatal(err)
	}
	log.Print("管理口令已生成，请从设备本地读取 password.txt")
	return p
}

// ---- authentication and request guards ------------------------------------

func (a *app) cookieValue() string { return a.sessions.create(time.Now()) }

func sessionToken(r *http.Request) string {
	if c, err := r.Cookie(sessionCookie); err == nil {
		return c.Value
	}
	return ""
}

func (a *app) authed(r *http.Request) bool {
	if !a.authEnabled() {
		return true
	}
	return a.sessions.valid(sessionToken(r), time.Now())
}

func (a *app) setSession(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
		// Secure only when the connection really is TLS (for example an
		// optional HTTPS reverse proxy); plain LAN HTTP keeps working.
		Secure: r.TLS != nil,
	})
}

func (a *app) validHost(r *http.Request) bool {
	// Block DNS rebinding; the intended entry point is the configured device IP only.
	return r.Host == a.addr
}

func (a *app) originOK(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	return origin == "" || origin == "http://"+a.addr || origin == "https://"+a.addr
}

func (a *app) checkPassword(submitted string) bool {
	// Compare fixed-length digests, so neither the content nor the length of
	// the stored password leaks through response timing.
	got := sha256.Sum256([]byte(submitted))
	want := sha256.Sum256([]byte(a.currentPassword()))
	return subtle.ConstantTimeCompare(got[:], want[:]) == 1
}

// mutationDenied validates a state-changing request: session, CSRF header and
// Origin. Maintenance state is reported separately by each handler when it
// takes the maintenance lock, with an accurate message instead of "forbidden".
func (a *app) mutationDenied(r *http.Request) (int, string) {
	switch {
	case r.Method != http.MethodPost:
		return http.StatusMethodNotAllowed, "method not allowed"
	case r.Header.Get("X-Desktop-Action") != "1" || !a.originOK(r):
		return http.StatusForbidden, "forbidden"
	case !a.authed(r):
		return http.StatusUnauthorized, "login required"
	}
	return 0, ""
}

// get wraps a read-only API route that requires a login when one is enabled.
func (a *app) get(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.authed(r) {
			fail(w, http.StatusUnauthorized, "login required")
			return
		}
		h(w, r)
	}
}

// post wraps a state-changing API route.
func (a *app) post(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if status, msg := a.mutationDenied(r); status != 0 {
			fail(w, status, msg)
			return
		}
		h(w, r)
	}
}

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	respond(w, status, map[string]string{"error": msg})
}

func remoteHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ---- routes ------------------------------------------------------------------

func (a *app) handler() http.Handler {
	mux := http.NewServeMux()
	staticAssets(mux)
	a.apkRoutes(mux)

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		respond(w, 200, map[string]string{"status": "ok", "version": version})
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if !a.authed(r) {
			_, _ = io.WriteString(w, loginPage)
			return
		}
		_, _ = io.WriteString(w, desktopPage)
	})

	mux.HandleFunc("POST /api/login", a.loginHandler)
	mux.HandleFunc("POST /api/logout", a.post(a.logoutHandler))
	mux.HandleFunc("GET /api/auth/config", a.get(func(w http.ResponseWriter, r *http.Request) {
		respond(w, 200, map[string]any{"enabled": a.authEnabled()})
	}))
	mux.HandleFunc("POST /api/auth/config", a.post(a.authConfigHandler))

	udp := a.udpConfigHandler(udpRunnerFor)
	mux.HandleFunc("GET /api/udp/config", a.get(udp))
	mux.HandleFunc("POST /api/udp/config", a.post(udp))
	mux.HandleFunc("GET /api/boot/config", a.get(a.bootStatusHandler))
	mux.HandleFunc("POST /api/boot/config", a.post(a.bootConfigHandler))

	mux.HandleFunc("GET /api/status", a.get(a.statusHandler))
	mux.HandleFunc("GET /api/metrics", a.get(a.metricsHandler))
	mux.HandleFunc("GET /api/apps", a.get(a.appsHandler))
	mux.HandleFunc("GET /api/app-info", a.get(a.appInfoHandler))
	mux.HandleFunc("GET /api/app-icon", a.get(a.appIconHandler))
	mux.HandleFunc("GET /api/screen", a.get(a.screenHandler))
	mux.HandleFunc("POST /api/control", a.post(a.controlHandler))
	mux.HandleFunc("GET /api/novnc/status", a.get(a.novncHandler))

	mux.HandleFunc("GET /api/update/check", a.get(a.updateCheckHandler))
	mux.HandleFunc("POST /api/update/apply", a.post(a.updateApplyHandler))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.validHost(r) {
			fail(w, 403, "invalid host")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' blob:; connect-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		mux.ServeHTTP(w, r)
	})
}

func (a *app) loginHandler(w http.ResponseWriter, r *http.Request) {
	if !a.originOK(r) {
		fail(w, 403, "forbidden")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	var in struct{ Password string }
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		fail(w, 400, "invalid json")
		return
	}
	if a.authEnabled() {
		host, now := remoteHost(r), time.Now()
		ok, limited := a.login.attempt(host, now, func() bool { return a.checkPassword(in.Password) })
		if limited {
			wait := retryAfterSeconds(a.login.retryAfter(host, now))
			w.Header().Set("Retry-After", wait)
			fail(w, 429, "登录尝试过多，请 "+wait+" 秒后重试")
			return
		}
		if !ok {
			fail(w, 401, "管理口令不正确")
			return
		}
	}
	a.setSession(w, r, a.sessions.create(time.Now()), int(sessionTTL.Seconds()))
	respond(w, 200, map[string]string{"status": "ok"})
}

func (a *app) logoutHandler(w http.ResponseWriter, r *http.Request) {
	a.sessions.revoke(sessionToken(r))
	a.setSession(w, r, "", -1)
	respond(w, 200, map[string]string{"status": "ok"})
}

func (a *app) authConfigHandler(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	var data struct {
		Enabled  *bool
		Password string
	}
	if err := json.NewDecoder(r.Body).Decode(&data); err != nil || data.Enabled == nil {
		fail(w, 400, "密码设置格式不正确")
		return
	}
	a.updater.Lock()
	defer a.updater.Unlock()
	if a.updating {
		fail(w, 409, "设备正在安装或更新")
		return
	}
	lock, err := acquireWriteMaintenanceWait(a.state, maintenanceWait)
	if err != nil {
		fail(w, 409, msgMaintenance)
		return
	}
	defer lock.Close()
	if !a.authed(r) {
		fail(w, 401, "login required")
		return
	}
	if err := a.setAuthConfig(*data.Enabled, data.Password); err != nil {
		fail(w, 400, err.Error())
		return
	}
	// Every other browser is signed out; the person who just made the
	// change (and was authorised to) keeps a fresh session.
	if *data.Enabled {
		a.setSession(w, r, a.sessions.create(time.Now()), int(sessionTTL.Seconds()))
	}
	respond(w, 200, map[string]any{"enabled": *data.Enabled, "status": "saved"})
}

func (a *app) bootStatusHandler(w http.ResponseWriter, r *http.Request) {
	status, err := getBootStatus(a.state)
	if err != nil {
		fail(w, 500, "无法读取自启设置")
		return
	}
	respond(w, 200, status)
}

func (a *app) bootConfigHandler(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	var data struct {
		Enabled *bool
		Method  string
	}
	if json.NewDecoder(r.Body).Decode(&data) != nil || data.Enabled == nil {
		fail(w, 400, "自启设置格式错误")
		return
	}
	lock, err := acquireWriteMaintenanceWait(a.state, maintenanceWait)
	if err != nil {
		fail(w, 409, msgMaintenance)
		return
	}
	defer lock.Close()
	if !a.authed(r) {
		fail(w, 401, "login required")
		return
	}
	var status bootStatus
	if *data.Enabled {
		status, err = requestBootMethod(a.state, data.Method)
	} else {
		status, err = setBootConfig(a.state, false)
	}
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	respond(w, 200, status)
}

func (a *app) udpConfigHandler(runnerFor func(string) udpRunner) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var (
			status udpStatus
			e      error
		)
		if r.Method == http.MethodGet {
			// A status probe only reads, so it shares the lock with remote
			// input instead of blocking taps for several seconds.
			lock, err := acquireSharedMaintenance(a.state)
			if err != nil {
				fail(w, 409, msgMaintenance)
				return
			}
			defer lock.Close()
			status, e = getUDPStatus(a.state, a.addr, runnerFor(a.state))
		} else {
			r.Body = http.MaxBytesReader(w, r.Body, 2048)
			var req udpRequest
			dec := json.NewDecoder(r.Body)
			dec.DisallowUnknownFields()
			if dec.Decode(&req) != nil {
				fail(w, 400, "无效 UDP 设置")
				return
			}
			// The web API cannot opt into or revoke Root authorization.
			switch req.Action {
			case "add", "remove", "clear", "apply":
			default:
				fail(w, 400, "未知 UDP 操作")
				return
			}
			lock, err := acquireWriteMaintenanceWait(a.state, maintenanceWait)
			if err != nil {
				fail(w, 409, msgMaintenance)
				return
			}
			defer lock.Close()
			if !a.authed(r) {
				fail(w, 401, "login required")
				return
			}
			status, e = changeUDP(a.state, a.addr, req, runnerFor(a.state))
		}
		if e != nil {
			fail(w, 400, e.Error())
			return
		}
		respond(w, 200, status)
	}
}
