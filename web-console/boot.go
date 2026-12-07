package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const bootPackage = "org.jiuliu.awd.boot"

type bootConfig struct {
	Enabled       bool   `json:"enabled"`
	Address       string `json:"address"`
	EnabledBootID string `json:"enabled_boot_id,omitempty"`
}
type bootStatus struct {
	Enabled    bool   `json:"enabled"`
	Prepared   bool   `json:"prepared"`
	Address    string `json:"address,omitempty"`
	Restored   bool   `json:"restored"`
	LastResult string `json:"last_result,omitempty"`
}

func readBootConfig(state string) (bootConfig, error) {
	var cfg bootConfig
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
func bootPrepared(state string) bool {
	b, err := os.ReadFile(filepath.Join(state, "boot-helper.ready"))
	if err != nil {
		return false
	}
	path := bootPackagePath()
	return path != "" && strings.TrimSpace(string(b)) == path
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
	status := bootStatus{Enabled: c.Enabled, Prepared: bootPrepared(state), Address: c.Address}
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
		if !bootPrepared(state) {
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
	if err = writeBootConfig(state, c); err != nil {
		return bootStatus{}, err
	}
	return getBootStatus(state)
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
	if _, err := os.Stat(filepath.Join(state, "current")); err != nil {
		return nil, err
	}
	lock, err := acquireWriteMaintenance(state)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	switch action {
	case "enable", "disable":
		return setBootConfig(state, action == "enable")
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
		return getBootStatus(state)
	case "run":
		cfg, e := readBootConfig(state)
		if e != nil {
			return nil, e
		}
		if !cfg.Enabled {
			return map[string]string{"result": "disabled"}, nil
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
