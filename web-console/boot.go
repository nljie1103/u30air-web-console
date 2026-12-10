package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const bootPackage = "org.jiuliu.awd.boot"

//go:embed boot-helper/awd-boot-helper.apk
var bundledBootAPK []byte

type bootConfig struct {
	RootReason    string `json:"root_reason,omitempty"`
	Fallback      bool   `json:"fallback,omitempty"`
	Method        string `json:"method,omitempty"`
	Enabled       bool   `json:"enabled"`
	Address       string `json:"address"`
	Pending       bool   `json:"pending,omitempty"`
	EnabledBootID string `json:"enabled_boot_id,omitempty"`
}
type bootStatus struct {
	RootReason     string `json:"root_reason,omitempty"`
	Fallback       bool   `json:"fallback"`
	Method         string `json:"method"`
	RootCleanup    bool   `json:"root_cleanup"`
	RootConfigured bool   `json:"root_configured"`
	Pending        bool   `json:"pending"`
	Installed      bool   `json:"installed"`
	Enabled        bool   `json:"enabled"`
	Prepared       bool   `json:"prepared"`
	Address        string `json:"address,omitempty"`
	Restored       bool   `json:"restored"`
	LastResult     string `json:"last_result,omitempty"`
}

func readBootConfig(state string) (bootConfig, error) {
	cfg := bootConfig{Method: "adb"}
	b, err := os.ReadFile(filepath.Join(state, "boot.json"))
	if os.IsNotExist(err) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err = json.Unmarshal(b, &cfg); err != nil {
		return cfg, err
	}
	if cfg.Method == "" {
		cfg.Method = "adb"
	}
	if cfg.Method != "adb" && cfg.Method != "magisk" {
		return cfg, errors.New("invalid boot method")
	}
	if cfg.Enabled && cfg.Address == "" {
		return cfg, errors.New("invalid boot configuration")
	}
	return cfg, nil
}
func writeBootConfig(state string, cfg bootConfig) error {
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return durableWrite(filepath.Join(state, "boot.json"), b, 0600)
}

// Record the APK installation path, not merely a boolean. Reinstallation or
// replacement requires a fresh owner-authorized local connection check.
func bootPackagePath() string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/system/bin/pm", "path", bootPackage).Output()
	path := strings.TrimSpace(string(out))
	if err != nil || !strings.HasPrefix(path, "package:/") || len(path) > 2048 {
		return ""
	}
	return path
}
func bootPrepared(state string) bool { return bootPreparedAt(state, bootPackagePath()) }

// bootPreparedAt checks the setup marker against an already resolved package
// path, so a status read runs the package manager once instead of twice.
func bootPreparedAt(state, path string) bool {
	b, err := os.ReadFile(filepath.Join(state, "boot-helper.ready"))
	return err == nil && path != "" && strings.TrimSpace(string(b)) == path
}
func bootID() string {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

type bootResult struct {
	ID      string `json:"boot_id"`
	Result  string `json:"result"`
	Address string `json:"address"`
}

func recordBootResult(state string, cfg bootConfig, result string) (any, error) {
	// A success during the same boot as configuration is not evidence of
	// recovery after a reboot. Record actual kernel boot identity and outcome.
	data, err := json.Marshal(bootResult{bootID(), result, cfg.Address})
	if err != nil {
		return nil, err
	}
	if err = durableWrite(filepath.Join(state, "boot-result.json"), data, 0600); err != nil {
		return nil, err
	}
	return map[string]string{"result": result}, nil
}
func getBootStatus(state string) (bootStatus, error) {
	c, err := readBootConfig(state)
	if err != nil {
		return bootStatus{}, err
	}
	rootConfigured := magiskBootConfigured(state)
	packagePath := bootPackagePath()
	status := bootStatus{RootReason: c.RootReason, Fallback: c.Fallback, Method: c.Method, RootConfigured: rootConfigured, RootCleanup: magiskBootTracked(state), Enabled: c.Enabled, Pending: c.Pending, Installed: packagePath != "", Prepared: bootPreparedAt(state, packagePath), Address: c.Address}
	if c.Method == "magisk" {
		status.Prepared = rootConfigured
	}
	if c.Enabled {
		b, e := os.ReadFile(filepath.Join(state, "boot-result.json"))
		var result bootResult
		id := bootID()
		if e == nil && json.Unmarshal(b, &result) == nil && id != "" && id == result.ID && id != c.EnabledBootID && result.Address == c.Address {
			status.LastResult = result.Result
			status.Restored = result.Result == "started" || result.Result == "running"
		}
	}
	return status, nil
}

// Caller owns maintenance lock. Only a previously authorized boot companion
// can establish the setup marker; enabling is never inferred from a flag.
func setBootConfig(state string, enabled bool) (bootStatus, error) {
	c, err := readBootConfig(state)
	if err != nil {
		return bootStatus{}, err
	}
	if enabled {
		if (c.Method == "magisk" && !magiskBootConfigured(state)) || (c.Method != "magisk" && !bootPrepared(state)) {
			return bootStatus{}, errors.New("请先安装并在 Android 设备上授权开机辅助组件")
		}
		previous, id, addr, e := currentInstallation(state)
		if e != nil || id.PID == 0 || addr == "" {
			return bootStatus{}, errors.New("无法确认当前服务监听地址")
		}
		if e = validateAssignedEndpoint(addr); e != nil {
			return bootStatus{}, e
		}
		if !waitManagedHealth(state, addr, releaseVersion(previous), id.PID, 1) {
			return bootStatus{}, errors.New("当前服务尚未通过实例就绪检查")
		}
		c.Address = addr
		if !c.Enabled {
			c.EnabledBootID = bootID()
		}
	}
	c.Enabled = enabled
	c.Pending = false
	if err = writeBootConfig(state, c); err != nil {
		return bootStatus{}, err
	}
	return getBootStatus(state)
}

// Both management surfaces share the bundled, signed companion. An existing
// identical package is reused; no repeated installation or permission reset.
func ensureBootCompanion(state string) error {
	path := bootPackagePath()
	if path != "" {
		name := strings.TrimPrefix(path, "package:")
		if info, e := os.Stat(name); e == nil && info.Size() == int64(len(bundledBootAPK)) {
			if data, e := os.ReadFile(name); e == nil && bytes.Equal(data, bundledBootAPK) {
				return nil
			}
		}
		// PM must verify the existing signer before an update; never trust
		// an unrelated APK merely because its package name matches.
	}
	f, e := os.CreateTemp(state, "boot-helper-*.apk")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(bundledBootAPK); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	return installPackageFile(ctx, f.Name())
}

// Record a device-owner enable request before opening the companion. The
// actual authorized local connection fulfills the pending request.
func requestBootEnable(state string) (bootStatus, error) {
	return autoBootEnable(state, false)
}

// Both entry points use the same policy. Only an explicit enable/retry
// requests existing root access. Passive status and startup never do so.
func autoBootEnable(state string, force bool) (bootStatus, error) {
	return autoBootEnableWith(state, force, enableMagiskBoot, requestBootEnableWithProbe)
}
func autoBootEnableWith(state string, force bool, root func(string) (bootStatus, error), adb func(string, bool) (bootStatus, error)) (bootStatus, error) {
	old, e := readBootConfig(state)
	if e != nil {
		return bootStatus{}, e
	}
	path := filepath.Join(state, "boot.json")
	original, readErr := os.ReadFile(path)
	if readErr != nil && !os.IsNotExist(readErr) {
		return bootStatus{}, readErr
	}
	restoreConfig := func() error {
		if os.IsNotExist(readErr) {
			if e := os.Remove(path); e != nil && !os.IsNotExist(e) {
				return e
			}
			return syncDirectory(state)
		}
		return durableWrite(path, original, 0600)
	}
	if result, rootErr := root(state); rootErr == nil {
		return result, nil
	} else {
		log.Printf("Root 自启未能使用，尝试普通自启：%v", rootErr)
		// A partially created hook is tracked by its intent and remains inert
		// in ADB mode. Restore the previous configuration if fallback fails.
		next := old
		next.Method = "adb"
		next.Fallback = true
		next.RootReason = rootErr.Error()
		if len(next.RootReason) > 1024 {
			next.RootReason = truncateUTF8(next.RootReason, 1024)
		}
		if old.Method != "adb" {
			next.Enabled = false
			next.Pending = false
		}
		if e = writeBootConfig(state, next); e != nil {
			if restore := restoreConfig(); restore != nil {
				return bootStatus{}, fmt.Errorf("%v; restore: %v", e, restore)
			}
			return bootStatus{}, e
		}
		result, adbErr := adb(state, force)
		if adbErr == nil {
			return result, nil
		}
		if restore := restoreConfig(); restore != nil {
			return bootStatus{}, fmt.Errorf("Root 自启不可用：%v；ADB 自启失败：%v；恢复设置失败：%v", rootErr, adbErr, restore)
		}
		return bootStatus{}, fmt.Errorf("Root 自启不可用：%v；ADB 自启失败：%v", rootErr, adbErr)
	}
}
func requestBootEnableWithProbe(state string, force bool) (bootStatus, error) {
	c, e := readBootConfig(state)
	if e != nil {
		return bootStatus{}, e
	}
	if c.Method == "magisk" {
		return setBootConfig(state, true)
	}
	if e := ensureBootCompanion(state); e != nil {
		return bootStatus{}, e
	}
	if bootPrepared(state) && !force && !c.Pending {
		return setBootConfig(state, true)
	}
	previous := c
	c.Pending = true
	if e = writeBootConfig(state, c); e != nil {
		return bootStatus{}, e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, e := exec.CommandContext(ctx, "/system/bin/am", "start", "-n", bootPackage+"/.SetupActivity").CombinedOutput()
	if e != nil || strings.Contains(string(out), "Error") {
		if rollbackErr := writeBootConfig(state, previous); rollbackErr != nil {
			return bootStatus{}, fmt.Errorf("无法打开辅助组件且设置恢复失败：%v；%v", e, rollbackErr)
		}
		return bootStatus{}, fmt.Errorf("无法打开开机辅助组件：%s (%v)", out, e)
	}
	return getBootStatus(state)
}

// Older v3.0.6 clients may still submit a method. Accept known values for
// compatibility, but use automatic selection instead of honoring a preference.
func requestBootMethod(state, method string) (bootStatus, error) {
	if method != "" && method != "adb" && method != "magisk" {
		return bootStatus{}, errors.New("未知自启方式")
	}
	return requestBootEnable(state)
}

// Update an installed companion after the daemon has passed readiness.
// The main service remains usable even if the optional update fails.
func refreshBootCompanionAfterReady(state string) error {
	cfg, e := readBootConfig(state)
	if e != nil {
		return e
	}
	path := bootPackagePath()
	if cfg.Method != "adb" || path == "" {
		return nil
	}
	data, e := os.ReadFile(strings.TrimPrefix(path, "package:"))
	if e != nil {
		return e
	}
	if bytes.Equal(data, bundledBootAPK) {
		return nil
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		lock, e := acquireWriteMaintenance(state)
		if e != nil {
			time.Sleep(time.Second)
			continue
		}
		defer lock.Close()
		_, id, _, e := currentInstallation(state)
		if e != nil || id.PID != os.Getpid() {
			return errors.New("自启辅助组件更新时服务实例已变化")
		}
		cfg, e = readBootConfig(state)
		if e != nil {
			return e
		}
		if cfg.Method != "adb" {
			return nil
		}
		if cfg.Enabled || cfg.Pending {
			_, e = requestBootEnableWithProbe(state, false)
			return e
		}
		return ensureBootCompanion(state)
	}
	return errors.New("设备维护未结束，自启辅助组件未更新")
}

// Called only inside an already-locked deployment transaction. A failed
// deployment restores boot.json alongside its original authentication.
func updateBootEndpoint(state, addr string) error {
	c, err := readBootConfig(state)
	if err != nil {
		return err
	}
	if !c.Enabled {
		return nil
	}
	c.Address = addr
	return writeBootConfig(state, c)
}

func runBootAction(state, action string) (any, error) {
	if action == "status" {
		return getBootStatus(state)
	}
	if action == "magisk-probe" {
		if e := verifyMagiskShellIdentity(); e != nil {
			return nil, e
		}
		previous, id, addr, e := currentInstallation(state)
		if e != nil || id.PID == 0 || !waitManagedHealth(state, addr, releaseVersion(previous), id.PID, 1) {
			return nil, errors.New("降权 Shell 无法核实当前服务")
		}
		return map[string]string{"result": "shell-ok"}, nil
	}
	if _, err := os.Stat(filepath.Join(state, "current")); err != nil {
		return nil, err
	}
	lock, err := acquireWriteMaintenance(state)
	if action == "probe" {
		for i := 0; err != nil && i < 50; i++ {
			time.Sleep(200 * time.Millisecond)
			lock, err = acquireWriteMaintenance(state)
		}
	}
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	switch action {
	case "enable":
		return requestBootEnable(state)
	case "recheck":
		return autoBootEnable(state, true)
	case "magisk-enable":
		return requestBootEnable(state)
	case "magisk-remove":
		return removeMagiskBoot(state)
	case "adb-enable":
		return requestBootMethod(state, "adb")
	case "magisk-use":
		return requestBootMethod(state, "magisk")
	case "disable":
		return setBootConfig(state, false)
	case "probe":
		path := bootPackagePath()
		if path == "" {
			return nil, errors.New("开机辅助组件未安装")
		}
		// The helper uses an explicitly authorized local ADB connection; no key
		// is installed and no Android debug property is changed by this command.
		if err = durableWrite(filepath.Join(state, "boot-helper.ready"), []byte(path+"\n"), 0600); err != nil {
			return nil, err
		}
		cfg, e := readBootConfig(state)
		if e != nil {
			return nil, e
		}
		if cfg.Pending && cfg.Method == "adb" {
			return setBootConfig(state, true)
		}
		return getBootStatus(state)
	case "run", "magisk-run":
		cfg, e := readBootConfig(state)
		if e != nil {
			return nil, e
		}
		if !cfg.Enabled || (action == "magisk-run") != (cfg.Method == "magisk") {
			return map[string]string{"result": "disabled"}, nil
		}
		if action == "magisk-run" {
			if e := verifyMagiskShellIdentity(); e != nil {
				return nil, e
			}
		}
		if action == "magisk-run" && !magiskBootConfigured(state) {
			return nil, errors.New("Magisk 自启未配置")
		}
		if e = validateAssignedEndpoint(cfg.Address); e != nil {
			return nil, e
		}
		previous, e := os.Readlink(filepath.Join(state, "current"))
		if e != nil || !releasePathRE.MatchString(previous) {
			return nil, errors.New("invalid boot release")
		}
		// A fresh boot may have reused the old PID. Never signal it. The daemon
		// lifetime lock is authoritative for modern releases.
		if !modernService(releaseVersion(previous)) {
			return nil, errors.New("unsupported boot release")
		}
		daemon, e := lockFile(state, "server.lock")
		if e != nil {
			id, identityErr := readServiceIdentity(state)
			if identityErr == nil && waitManagedHealth(state, cfg.Address, releaseVersion(previous), id.PID, 1) {
				return recordBootResult(state, cfg, "running")
			}
			return nil, errors.New("service starting or identity unknown")
		}
		daemon.Close()
		if e = removeRuntimeFiles(state); e != nil {
			return nil, e
		}
		child, e := launchManaged(state, cfg.Address, lock)
		if e != nil {
			return nil, e
		}
		if !waitManagedHealth(state, cfg.Address, releaseVersion(previous), child.Process.Pid, 20) {
			_ = childStopped(child)
			return nil, errors.New("boot service not ready")
		}
		_ = child.Process.Release()
		return recordBootResult(state, cfg, "started")
	default:
		return nil, fmt.Errorf("unknown boot action")
	}
}
