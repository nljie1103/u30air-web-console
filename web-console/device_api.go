package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maintenanceWait  = 2 * time.Second // how long a settings change waits for in-flight input
	releaseCheckTTL  = 2 * time.Minute
	releaseApplyTTL  = 30 * time.Second
	updateApplyLimit = 6 * time.Minute
)

func runWith(ctx context.Context, exe string, args ...string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	out, e := exec.CommandContext(cctx, exe, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), e
}

var packageRe = regexp.MustCompile("^([a-zA-Z_][a-zA-Z0-9_]*)([.][a-zA-Z_][a-zA-Z0-9_]*)+$")

const maxListedApps = 300

func installedApps(ctx context.Context, run androidCommand) ([]string, bool, error) {
	v, err := run(ctx, "/system/bin/pm", "list", "packages", "-3")
	if err != nil {
		return nil, false, fmt.Errorf("读取 Android 应用列表失败: %w", err)
	}
	return parseInstalledApps(v)
}

// pmFailureLine recognises a real package-manager failure in output that also
// carries stderr. Harmless notices some firmwares print (linker warnings, JIT
// messages) are ignored instead of discarding the whole app list.
var pmFailureLine = regexp.MustCompile(`(?i)(^(error|failure)\b|exception|permission denial|can't find service|cannot|unable to)`)

func parseInstalledApps(v string) ([]string, bool, error) {
	result := make([]string, 0)
	seen := make(map[string]bool)
	failed := false
	for _, line := range strings.Split(v, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "package:") {
			if pmFailureLine.MatchString(line) {
				failed = true
			}
			continue
		}
		name := strings.TrimPrefix(line, "package:")
		if !packageRe.MatchString(name) || seen[name] {
			continue
		}
		seen[name] = true
		if len(result) >= maxListedApps {
			return result, true, nil
		}
		result = append(result, name)
	}
	if failed && len(result) == 0 {
		return nil, false, errors.New("Android 包管理器返回异常")
	}
	return result, false, nil
}

// deviceProps are read-only build properties; they cannot change without a
// reboot, which also restarts this service. Every open console polls the
// status, so they are read once instead of spawning four getprop processes
// per poll.
type deviceProps struct {
	mu   sync.Mutex
	vals map[string]string
}

func (d *deviceProps) get(ctx context.Context, run androidCommand) map[string]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.vals != nil {
		return d.vals
	}
	prop := func(key string) string {
		v, _ := run(ctx, "/system/bin/getprop", key)
		return strings.TrimSpace(v)
	}
	vals := map[string]string{
		"manufacturer": prop("ro.product.manufacturer"),
		"model":        prop("ro.product.model"),
		"android":      prop("ro.build.version.release"),
		"abi":          prop("ro.product.cpu.abi"),
	}
	// Cache only a complete answer; an early-boot or timed-out read is retried.
	if vals["model"] != "" && vals["android"] != "" && vals["abi"] != "" {
		d.vals = vals
	}
	return vals
}

func (a *app) statusHandler(w http.ResponseWriter, r *http.Request) {
	p := a.props.get(r.Context(), a.runner())
	respond(w, 200, map[string]any{
		"version": version, "manufacturer": p["manufacturer"], "model": p["model"],
		"android": p["android"], "abi": p["abi"],
	})
}

func (a *app) metricsHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	respond(w, 200, measureDevice(ctx))
}

func (a *app) appsHandler(w http.ResponseWriter, r *http.Request) {
	packages, truncated, err := installedApps(r.Context(), a.runner())
	if err != nil {
		fail(w, 502, err.Error())
		return
	}
	if r.URL.Query().Get("refresh") == "1" {
		a.metadata.invalidate()
	}
	respond(w, 200, map[string]any{"packages": packages, "truncated": truncated})
}

// App labels and icons are loaded lazily, after the lightweight app list.
// Access is restricted to authenticated users; no external icon provider.
func (a *app) appInfoHandler(w http.ResponseWriter, r *http.Request) {
	pkg := r.URL.Query().Get("package")
	if !packageRe.MatchString(pkg) {
		fail(w, 400, "invalid package name")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	meta := a.metadata.get(ctx, a.state, pkg)
	respond(w, 200, map[string]any{"package": meta.Package, "label": meta.Label, "hasIcon": meta.HasIcon})
}

func (a *app) appIconHandler(w http.ResponseWriter, r *http.Request) {
	pkg := r.URL.Query().Get("package")
	if !packageRe.MatchString(pkg) {
		fail(w, 400, "invalid package name")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	meta := a.metadata.get(ctx, a.state, pkg)
	if !meta.HasIcon || len(meta.Icon) < 8 {
		fail(w, 404, "icon unavailable")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(meta.Icon)))
	// An icon only changes with its app; the page adds a cache-busting
	// generation to the URL when the app list is refreshed.
	w.Header().Set("Cache-Control", "private, max-age=600")
	_, _ = w.Write(meta.Icon)
}

func (a *app) screenHandler(w http.ResponseWriter, r *http.Request) {
	capture := a.capture
	if capture == nil {
		capture = captureScreen
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	b, err := a.screen.get(ctx, capture, time.Now)
	if err != nil {
		fail(w, 503, "当前设备无法提供屏幕画面")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	_, _ = w.Write(b)
}

func (a *app) novncHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	url, reason := probeNoVNC(ctx, a.addr)
	respond(w, 200, map[string]any{"available": url != "", "url": url, "reason": reason})
}

// ---- remote control ------------------------------------------------------------

type controlRequest struct {
	Action  string
	Package string
	X       int
	Y       int
	X2      int
	Y2      int
	Confirm string
}

var errInvalidCoordinates = errors.New("invalid coordinates")

// inputArgs maps an input action to Android `input` arguments. isInput is
// false for actions handled elsewhere (power, launch, uninstall).
func inputArgs(in controlRequest) (args []string, isInput bool, err error) {
	valid := func(v int) bool { return v >= 0 && v <= 16384 }
	switch in.Action {
	case "home":
		return []string{"keyevent", "3"}, true, nil
	case "back":
		return []string{"keyevent", "4"}, true, nil
	case "recents":
		return []string{"keyevent", "187"}, true, nil
	case "wake":
		return []string{"keyevent", "224"}, true, nil // KEYCODE_WAKEUP: only wakes, does not unlock
	case "screenoff":
		return []string{"keyevent", "223"}, true, nil // KEYCODE_SLEEP: sleep without power toggle
	case "tap":
		if !valid(in.X) || !valid(in.Y) {
			return nil, true, errInvalidCoordinates
		}
		return []string{"tap", strconv.Itoa(in.X), strconv.Itoa(in.Y)}, true, nil
	case "swipe":
		if !valid(in.X) || !valid(in.Y) || !valid(in.X2) || !valid(in.Y2) {
			return nil, true, errInvalidCoordinates
		}
		return []string{"swipe", strconv.Itoa(in.X), strconv.Itoa(in.Y), strconv.Itoa(in.X2), strconv.Itoa(in.Y2), "320"}, true, nil
	}
	return nil, false, nil
}

func (a *app) controlHandler(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	var in controlRequest
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		fail(w, 400, "invalid request")
		return
	}
	// A shared lock: taps, launches and other device actions may overlap
	// with each other, but never with a deployment, update or settings
	// change, which hold the lock exclusively. In v3.0.x every tap took the
	// exclusive lock, so a second tap during the first was rejected.
	lock, err := acquireSharedMaintenance(a.state)
	if err != nil {
		fail(w, 409, msgMaintenance)
		return
	}
	defer lock.Close()
	// The password settings may have changed while this request waited.
	if !a.authed(r) {
		fail(w, 401, "login required")
		return
	}
	run := a.runner()
	if args, isInput, argErr := inputArgs(in); isInput {
		if argErr != nil {
			fail(w, 400, argErr.Error())
			return
		}
		a.inputMu.Lock()
		output, e := run(r.Context(), "/system/bin/input", args...)
		a.inputMu.Unlock()
		if e != nil || strings.Contains(output, "No activities found") || strings.Contains(output, "monkey aborted") {
			log.Printf("desktop action %q failed: %v %s", in.Action, e, output)
			fail(w, 503, "操作未成功，可能是系统限制了输入权限")
			return
		}
		a.screen.invalidate()
		respond(w, 200, map[string]string{"status": "sent"})
		return
	}
	switch in.Action {
	case "reboot", "shutdown":
		expected := "重启"
		if in.Action == "shutdown" {
			expected = "关机"
		}
		if in.Confirm != expected {
			fail(w, 400, "请确认操作：必须填写“"+expected+"”")
			return
		}
		// Android's svc power manager. This does not silently elevate
		// privileges; some OEM builds restrict these operations.
		if err := executePowerAction(r.Context(), in.Action, run); err != nil {
			log.Printf("power %s rejected: %v", in.Action, err)
			fail(w, 503, err.Error())
			return
		}
	case "uninstall":
		if in.Confirm != in.Package || !packageRe.MatchString(in.Package) {
			fail(w, 400, "请确认完整应用包名")
			return
		}
		if in.Package == bootPackage {
			cfg, e := readBootConfig(a.state)
			if e != nil || cfg.Method != "magisk" && (cfg.Enabled || cfg.Pending) {
				fail(w, 409, "请先关闭设备开机自启")
				return
			}
		}
		if err := uninstallUserApp(r.Context(), in.Package, run); err != nil {
			fail(w, 400, err.Error())
			return
		}
		a.metadata.invalidate()
		respond(w, 200, map[string]string{"status": "uninstalled"})
		return
	case "launch":
		if !packageRe.MatchString(in.Package) {
			fail(w, 400, "invalid package name")
			return
		}
		if err := launchInstalledApp(r.Context(), in.Package, run); err != nil {
			log.Printf("desktop launch %q failed: %v", in.Package, err)
			fail(w, 503, err.Error())
			return
		}
		a.screen.invalidate()
	default:
		fail(w, 400, "unknown action")
		return
	}
	respond(w, 200, map[string]string{"status": "sent"})
}

// ---- online update ---------------------------------------------------------------

func (a *app) updateCheckHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	rel, fetched, stale, err := a.latestRelease(ctx, releaseCheckTTL)
	if err != nil {
		fail(w, 502, "检查更新失败："+err.Error())
		return
	}
	respond(w, 200, map[string]any{
		"current": version, "latest": rel.Version,
		"available": versionNewer(rel.Version, version), "notes": rel.Notes,
		"checkedAt": fetched.Unix(), "stale": stale,
		"signed": rel.SigURL != "", "signatureRequired": len(a.trustedKeys()) > 0,
	})
}

func (a *app) updateApplyHandler(w http.ResponseWriter, r *http.Request) {
	// The body is optional so a page cached from v3.0.x keeps working. A
	// current page sends the version whose notes the person actually read.
	var want struct{ Version string }
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	if err := json.NewDecoder(r.Body).Decode(&want); err != nil && !errors.Is(err, io.EOF) {
		fail(w, 400, "更新请求格式不正确")
		return
	}
	if want.Version != "" && !releaseTagRe.MatchString("v"+want.Version) {
		fail(w, 400, "更新版本号不正确")
		return
	}
	a.updater.Lock()
	if a.updating {
		a.updater.Unlock()
		fail(w, 409, "已有安装或更新任务")
		return
	}
	a.updating = true
	a.updater.Unlock()
	restart := false
	defer func() {
		if !restart {
			a.updater.Lock()
			a.updating = false
			a.updater.Unlock()
		}
	}()
	// Downloading can legitimately take minutes on a cellular link; the
	// server-wide write timeout would otherwise cut the response off.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(updateApplyLimit + 30*time.Second))
	ctx, cancel := context.WithTimeout(context.Background(), updateApplyLimit)
	defer cancel()
	rel, _, _, e := a.latestRelease(ctx, releaseApplyTTL)
	switch {
	case e != nil:
	case want.Version != "" && rel.Version != want.Version:
		fail(w, 409, "最新版本已变为 v"+rel.Version+"，请重新检查更新并阅读说明后再安装")
		return
	case !versionNewer(rel.Version, version):
		e = errors.New("当前没有更新版本")
	default:
		e = a.install(ctx, rel, r)
	}
	if e != nil {
		log.Printf("update error: %v", e)
		fail(w, 502, "更新失败："+e.Error())
		return
	}
	restart = true
	respond(w, 200, map[string]any{"status": "restarting", "version": rel.Version})
}
