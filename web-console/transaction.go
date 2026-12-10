package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const recoveryFile = "deployment-recovery"

// All production transactions run on the Android device. A job's upload
// directory is private and is never used as live configuration.
type deploymentRequest struct {
	Operation     string `json:"operation"`
	Version       string `json:"version"`
	Address       string `json:"address"`
	AuthEnabled   *bool  `json:"auth_enabled"`
	AuthPassword  string `json:"auth_password"`
	AuthConfirmed bool   `json:"auth_change_confirmed"`
	PreservePort  bool   `json:"preserve_port"`
	Replace       bool   `json:"replace"`
}

type savedFile struct {
	Path   string `json:"path"`
	Mode   uint32 `json:"mode"`
	Exists bool   `json:"exists"`
}
type transactionJournal struct {
	Schema    int         `json:"schema"`
	Operation string      `json:"operation"`
	Backup    string      `json:"backup"`
	Previous  string      `json:"previous"`
	Address   string      `json:"address"`
	Files     []savedFile `json:"files"`
}

func syncDirectory(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func durableWrite(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".awd-write-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func recoveryClear(state string) error {
	entries, err := os.ReadDir(state)
	if err != nil {
		return err
	}
	legacyStage := func(name string) bool {
		return strings.HasSuffix(name, ".next") || name == "current.new"
	}
	for _, e := range entries {
		if e.Name() == recoveryFile || strings.HasSuffix(e.Name(), ".rollback") || strings.HasSuffix(e.Name(), ".before-edit") {
			return errors.New("unresolved recovery; original backups preserved")
		}
		if legacyStage(e.Name()) {
			return errors.New("legacy shared staging detected; close old manager and inspect retained files")
		}
	}
	// 3.0.0 CLI also staged desktopd.next inside a release directory.
	// Never remove an unknown legacy transaction's candidate or backup.
	releases, err := os.ReadDir(filepath.Join(state, "releases"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, release := range releases {
		if !release.IsDir() || !releaseTagRe.MatchString("v"+release.Name()) {
			continue
		}
		files, err := os.ReadDir(filepath.Join(state, "releases", release.Name()))
		if err != nil {
			return err
		}
		for _, file := range files {
			if legacyStage(file.Name()) || strings.HasSuffix(file.Name(), ".rollback") || strings.HasSuffix(file.Name(), ".before-edit") {
				return errors.New("legacy shared staging or recovery detected; original files preserved")
			}
		}
	}
	return nil
}

func acquireWriteMaintenance(state string) (*os.File, error) {
	lock, err := acquireMaintenance(state)
	if err != nil {
		return nil, err
	}
	if err = recoveryClear(state); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

func openTransaction(state, kind, previous, oldAddr string, paths []string) (transactionJournal, error) {
	j := transactionJournal{Schema: 1, Operation: kind, Previous: previous, Address: oldAddr}
	backup, err := os.MkdirTemp(state, ".recovery-")
	if err != nil {
		return j, err
	}
	j.Backup = filepath.Base(backup)
	prepared := false
	defer func() {
		if !prepared {
			// Before the journal is published no live files have been changed.
			// Retain the directory if the journal exists after a failed fsync.
			if _, e := os.Lstat(filepath.Join(state, recoveryFile)); os.IsNotExist(e) {
				_ = os.RemoveAll(backup)
			}
		}
	}()
	for i, rel := range paths {
		f := savedFile{Path: rel}
		src := filepath.Join(state, rel)
		info, e := os.Lstat(src)
		if e == nil {
			if !info.Mode().IsRegular() {
				return j, fmt.Errorf("invalid live file: %s", rel)
			}
			f.Exists = true
			f.Mode = uint32(info.Mode().Perm())
			if e = copyFile(src, filepath.Join(backup, strconv.Itoa(i)), info.Mode().Perm()); e != nil {
				return j, e
			}
		} else if !os.IsNotExist(e) {
			return j, e
		}
		j.Files = append(j.Files, f)
	}
	payload, err := json.Marshal(j)
	if err != nil {
		return j, err
	}
	if err = durableWrite(filepath.Join(state, recoveryFile), payload, 0600); err != nil {
		return j, err
	}
	prepared = true
	return j, nil
}

func finishTransaction(state string, j transactionJournal) error {
	if err := os.Remove(filepath.Join(state, recoveryFile)); err != nil {
		return err
	}
	if err := syncDirectory(state); err != nil {
		return err
	}
	// Commit is durable before the backup is reclaimed. A leftover private
	// backup cannot be mistaken for another transaction's active snapshot.
	_ = os.RemoveAll(filepath.Join(state, j.Backup))
	return nil
}

func restoreTransaction(state string, j transactionJournal) error {
	for i, f := range j.Files {
		path := filepath.Join(state, f.Path)
		if f.Exists {
			if err := copyFile(filepath.Join(state, j.Backup, strconv.Itoa(i)), path, os.FileMode(f.Mode)); err != nil {
				return err
			}
		} else if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		} else if releasePathRE.MatchString(f.Path) {
			// Remove only empty release directories created by this transaction.
			_ = os.Remove(filepath.Dir(path))
			_ = os.Remove(filepath.Join(state, "releases"))
		}
	}
	if j.Previous == "" {
		if err := os.Remove(filepath.Join(state, "current")); err != nil && !os.IsNotExist(err) {
			return err
		}
	} else if err := symlinkSwap(state, j.Previous); err != nil {
		return err
	}
	return syncDirectory(state)
}

func removeRuntimeFiles(state string) error {
	for _, name := range []string{"server.pid", "server.identity", "health.port"} {
		if err := os.Remove(filepath.Join(state, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func currentInstallation(state string) (string, serviceIdentity, string, error) {
	previous, err := os.Readlink(filepath.Join(state, "current"))
	if err != nil && !os.IsNotExist(err) {
		return "", serviceIdentity{}, "", err
	}
	if previous != "" && !releasePathRE.MatchString(previous) {
		return "", serviceIdentity{}, "", errors.New("invalid current release pointer")
	}
	id, err := readServiceIdentity(state)
	if os.IsNotExist(err) {
		probe, e := lockFile(state, "server.lock")
		if e != nil {
			return "", serviceIdentity{}, "", errors.New("service process identity unavailable while daemon lock held")
		}
		probe.Close()
		return previous, serviceIdentity{}, "", nil
	}
	if err != nil {
		return "", serviceIdentity{}, "", err
	}
	if previous == "" || id.Exe != filepath.Join(state, previous) {
		return "", serviceIdentity{}, "", errors.New("running service does not match current release")
	}
	addr, err := runningEndpoint(id)
	return previous, id, addr, err
}

func validateAssignedEndpoint(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	n, err := strconv.Atoi(port)
	if err != nil || n < 1024 || n > 65535 || strconv.Itoa(n) != port ||
		ip == nil || ip.To4() == nil || !ip.IsPrivate() {
		return errors.New("invalid private IPv4 listener")
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return fmt.Errorf("cannot confirm network interfaces: %w", err)
	}
	for _, iface := range interfaces {
		if wanOrTunnelInterface(iface.Name) {
			continue
		}
		addresses, e := iface.Addrs()
		if e != nil {
			return fmt.Errorf("cannot confirm addresses: %w", e)
		}
		for _, a := range addresses {
			p, _, e := net.ParseCIDR(a.String())
			if e == nil && p.Equal(ip) {
				return nil
			}
		}
	}
	return errors.New("listener address is not assigned to a usable device interface")
}

func priorAuth(state, previous string) (authConfig, bool, error) {
	legacy, err := os.ReadFile(filepath.Join(state, "password.txt"))
	if err != nil && !os.IsNotExist(err) {
		return authConfig{}, false, err
	}
	legacyPass := readPasswordFile(legacy)
	_, authErr := os.Lstat(filepath.Join(state, "auth.json"))
	if authErr != nil && !os.IsNotExist(authErr) {
		return authConfig{}, false, authErr
	}
	existing := previous != "" || authErr == nil || err == nil
	cfg, e := loadAuthConfig(state, legacyPass)
	if e != nil {
		return authConfig{}, false, e
	}
	if existing && cfg.Enabled && cfg.Password == "" {
		return cfg, existing, errors.New("existing authentication cannot be read")
	}
	return cfg, existing, nil
}

func validateStageFile(path string, max int64) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > max {
		return fmt.Errorf("invalid staged file: %s", filepath.Base(path))
	}
	return nil
}

func childStopped(child *exec.Cmd) bool {
	if child == nil {
		return true
	}
	pid := child.Process.Pid
	_ = child.Process.Kill()
	_ = child.Wait()
	_, err := processIdentity(pid)
	// A reused PID is conservatively left for inspection rather than killed.
	return os.IsNotExist(err)
}

func releaseVersion(path string) string { return strings.Split(path, "/")[1] }

// The caller owns the same update.lock for the entire operation, including
// backup, restart and rollback. It never releases the lock to a host command.
func deployTransaction(state, stage string, req deploymentRequest, lock *os.File) error {
	previous, oldID, oldAddr, err := currentInstallation(state)
	if err != nil {
		return err
	}
	if req.Operation == "auth" && (previous == "" || oldAddr == "") {
		return errors.New("web console is not running")
	}
	cfg, existing, err := priorAuth(state, previous)
	if err != nil {
		return err
	}
	if req.AuthEnabled != nil {
		if existing && !req.AuthConfirmed {
			return errors.New("existing authentication requires explicit confirmation")
		}
		if *req.AuthEnabled && req.AuthPassword == "" {
			if req.Operation != "auth" || !cfg.Enabled || cfg.Password == "" {
				return errors.New("password required")
			}
			req.AuthPassword = cfg.Password
		}
		cfg = authConfig{Enabled: *req.AuthEnabled, Password: req.AuthPassword}
		if !cfg.Enabled {
			cfg.Password = ""
		}
	}
	var targetRel, target, version string
	paths := []string{"start.sh", "stop.sh", "auth.json", "password.txt", "boot.json"}
	if req.Operation == "deploy" {
		if !releaseTagRe.MatchString("v" + req.Version) {
			return errors.New("invalid candidate version")
		}
		if (magiskBootTracked(state) && !bootMagiskVersionSupported(req.Version)) || (magiskLegacyHook(state) && !magiskLegacyVersionSupported(req.Version)) {
			return errors.New("旧版不能安全处理已配置的 Root 自启脚本，请先卸载设备端服务再降级")
		}
		if !udpVersionSupported(req.Version) {
			if _, e := os.Stat(filepath.Join(state, udpFile)); e == nil {
				return errors.New("请先清除 UDP 规则再降级至不支持该功能的版本")
			} else if !os.IsNotExist(e) {
				return e
			}
			if udpRootEnabled(state) {
				return errors.New("请先关闭 Root 防火墙管理再降级")
			}
		}
		targetRel = filepath.Join("releases", req.Version, "desktopd")
		if previous == targetRel && !req.Replace {
			return errors.New("same version installed; use Windows Manager for safe reinstall")
		}
		target = filepath.Join(state, targetRel)
		version = req.Version
		if req.PreservePort && oldAddr != "" {
			host, _, e := net.SplitHostPort(req.Address)
			_, port, e2 := net.SplitHostPort(oldAddr)
			if e != nil || e2 != nil {
				return errors.New("invalid listener")
			}
			req.Address = net.JoinHostPort(host, port)
		}
		if err = validateAssignedEndpoint(req.Address); err != nil {
			return err
		}
		policy, e := readUDPConfig(state)
		if e != nil {
			return e
		}
		for _, t := range policy.Targets {
			if t.Interface != udpInterface(req.Address) {
				return errors.New("存在其他局域网接口的 UDP 限制，请先清除后再迁移服务地址")
			}
		}

		if err = validateStageFile(filepath.Join(stage, "desktopd"), 24<<20); err != nil {
			return err
		}
		for _, name := range []string{"start.sh", "stop.sh"} {
			if err = validateStageFile(filepath.Join(stage, name), 256<<10); err != nil {
				return err
			}
		}
		paths = append(paths, targetRel)
	} else if req.Operation == "auth" {
		if req.AuthEnabled == nil {
			return errors.New("authentication change missing")
		}
		targetRel = previous
		version = releaseVersion(previous)
		req.Address = oldAddr
		if err = validateAssignedEndpoint(req.Address); err != nil {
			return err
		}
	} else {
		return errors.New("invalid deployment operation")
	}
	if previous != "" {
		for _, name := range []string{"start.sh", "stop.sh"} {
			if err = validateStageFile(filepath.Join(state, name), 256<<10); err != nil {
				return err
			}
		}
		if err = validateStageFile(filepath.Join(state, previous), 24<<20); err != nil {
			return err
		}
	}
	j, err := openTransaction(state, req.Operation, previous, oldAddr, paths)
	if err != nil {
		return err
	}
	// The original daemon may still be running if stop fails. Never restore
	// files over a live executable or a process whose identity is uncertain.
	if oldID.PID != 0 {
		if err = stopIdentity(oldID); err != nil {
			return fmt.Errorf("cannot confirm original service stopped; recovery retained: %w", err)
		}
	}
	var child *exec.Cmd
	runErr := func() error {
		if err = removeRuntimeFiles(state); err != nil {
			return err
		}
		if req.Operation == "deploy" {
			if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				return err
			}
			if err = copyFile(filepath.Join(stage, "desktopd"), target, 0700); err != nil {
				return err
			}
			for _, name := range []string{"start.sh", "stop.sh"} {
				if err = copyFile(filepath.Join(stage, name), filepath.Join(state, name), 0700); err != nil {
					return err
				}
			}
			if err = symlinkSwap(state, targetRel); err != nil {
				return err
			}
			if err = syncDirectory(state); err != nil {
				return err
			}
		}
		if req.AuthEnabled != nil {
			if err = storeAuthConfig(state, cfg); err != nil {
				return err
			}
		}
		child, err = launchManaged(state, req.Address, lock)
		if err != nil {
			return err
		}
		if !waitManagedHealth(state, req.Address, version, child.Process.Pid, 20) {
			return errors.New("new service instance failed readiness check")
		}
		return updateBootEndpoint(state, req.Address)
	}()
	if runErr == nil {
		_ = child.Process.Release()
		return finishTransaction(state, j)
	}
	if !childStopped(child) {
		return fmt.Errorf("new process did not stop; recovery retained: %w", runErr)
	}
	if err = removeRuntimeFiles(state); err != nil {
		return fmt.Errorf("runtime recovery failed; backups retained: %w", err)
	}
	if err = restoreTransaction(state, j); err != nil {
		return fmt.Errorf("file recovery failed; backups retained: %w", err)
	}
	if oldAddr != "" {
		restored, e := launchManaged(state, oldAddr, lock)
		if e != nil {
			return fmt.Errorf("old service restart failed; backups retained: %w", e)
		}
		if !waitManagedHealth(state, oldAddr, releaseVersion(previous), restored.Process.Pid, 20) {
			_ = childStopped(restored)
			return errors.New("old instance recovery not ready; backups retained")
		}
		_ = restored.Process.Release()
	}
	if err = finishTransaction(state, j); err != nil {
		return fmt.Errorf("recovery cleanup failed: %w", err)
	}
	return fmt.Errorf("deployment failed; previous state restored: %w", runErr)
}

// Uninstall must never unlink the maintenance lock, even for a stopped
// legacy installation. Removing that inode splits exclusive ownership.
func uninstallTransaction(state string) error {
	previous, id, addr, err := currentInstallation(state)
	if err != nil {
		return err
	}
	if previous == "" {
		return errors.New("no managed installation to uninstall")
	}
	if magiskBootTracked(state) {
		if _, e := removeMagiskBoot(state); e != nil {
			return fmt.Errorf("无法移除 Magisk 自启脚本，已取消卸载：%w", e)
		}
	}
	if err = cleanupUDPOnUninstall(state); err != nil {
		return fmt.Errorf("无法安全清除本项目 UDP 规则，已取消卸载：%w", err)
	}
	j, err := openTransaction(state, "uninstall", previous, addr, nil)
	if err != nil {
		return err
	}
	if id.PID != 0 {
		if err = stopIdentity(id); err != nil {
			return fmt.Errorf("cannot stop service; recovery retained: %w", err)
		}
	}
	// Rename live files into a private recovery directory first. A partial
	// failure does not destroy the only copy of the user's configuration.
	backup := filepath.Join(state, j.Backup)
	entries, err := os.ReadDir(state)
	if err != nil {
		return err
	}
	var moved []string
	for _, e := range entries {
		name := e.Name()
		if name == "update.lock" || name == "server.lock" || name == recoveryFile || name == j.Backup {
			continue
		}
		if err = os.Rename(filepath.Join(state, name), filepath.Join(backup, name)); err != nil {
			for i := len(moved) - 1; i >= 0; i-- {
				_ = os.Rename(filepath.Join(backup, moved[i]), filepath.Join(state, moved[i]))
			}
			return fmt.Errorf("uninstall incomplete; recovery retained: %w", err)
		}
		moved = append(moved, name)
	}
	if err = syncDirectory(state); err != nil {
		return err
	}
	return finishTransaction(state, j)
}

func executeDeploymentJob(state, stage string, req deploymentRequest, address *string) error {
	if err := os.MkdirAll(state, 0700); err != nil {
		return err
	}
	lock, err := acquireWriteMaintenance(state)
	if err != nil {
		return fmt.Errorf("service busy or unresolved recovery: %w", err)
	}
	defer lock.Close()
	switch req.Operation {
	case "deploy", "auth":
		if err := deployTransaction(state, stage, req, lock); err != nil {
			return err
		}
		_, _, endpoint, err := currentInstallation(state)
		if err != nil || endpoint == "" {
			return errors.New("committed service endpoint unavailable")
		}
		*address = endpoint
		return nil
	case "uninstall":
		return uninstallTransaction(state)
	case "apk":
		path := filepath.Join(stage, "payload.apk")
		if err := validateStageFile(path, 128<<20); err != nil {
			return err
		}
		if err := validateAPK(path); err != nil {
			return err
		}
		return installPackageFile(context.Background(), path)
	default:
		return errors.New("unknown device maintenance operation")
	}
}

// The detached worker is the only writer of its own result; the submitting
// host can disappear without interrupting the device transaction.
func readDeploymentRequest(stage string) (deploymentRequest, error) {
	var req deploymentRequest
	f, err := os.Open(filepath.Join(stage, "request.json"))
	if err != nil {
		return req, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return req, err
	}
	if !info.Mode().IsRegular() || info.Size() > 16<<10 {
		return req, errors.New("invalid job request file")
	}
	dec := json.NewDecoder(io.LimitReader(f, 16<<10))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&req); err != nil {
		return req, err
	}
	var extra any
	if err = dec.Decode(&extra); err != io.EOF {
		return req, errors.New("unexpected trailing job request data")
	}
	return req, nil
}

func waitForJobResult(stage string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(filepath.Join(stage, "result.json"))
		if err == nil {
			var result struct {
				OK    bool
				Error string
			}
			if err = json.Unmarshal(b, &result); err != nil {
				return err
			}
			if result.OK {
				return nil
			}
			return errors.New(result.Error)
		}
		if !os.IsNotExist(err) {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("device transaction still pending")
}

func validateAPK(path string) error {
	z, err := zip.OpenReader(path)
	if err != nil {
		return errors.New("文件不是有效 APK")
	}
	defer z.Close()
	for _, f := range z.File {
		if f.Name == "AndroidManifest.xml" && f.UncompressedSize64 > 0 {
			return nil
		}
	}
	return errors.New("仅支持包含 AndroidManifest.xml 的单文件 APK")
}

// The web upload and detached Windows job use the same package-manager
// invocation and acquire the same device lock before calling it.
func installPackageFile(ctx context.Context, path string) error {
	installCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(installCtx, "pm", "install", "-r", path)
	// Android's pm wrapper can leave a cmd child alive with inherited pipes.
	// Keep the timeout effective even if that child stalls.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	result := strings.TrimSpace(string(out))
	if err != nil || !pmSucceeded(result) {
		return fmt.Errorf("Android 安装失败：%s (%v)", truncateUTF8(result, 600), err)
	}
	return nil
}

// pmSucceeded accepts package-manager output whose final line is "Success".
// Some firmwares print harmless warnings (linker, streaming, JIT) before it,
// and the exact whole-output match used in v3.0.x then reported a completed
// install as failed. An explicit Failure line still counts as failure.
func pmSucceeded(output string) bool {
	last := ""
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Failure") {
			return false
		}
		if line != "" {
			last = line
		}
	}
	return last == "Success"
}
