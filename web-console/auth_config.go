package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Password is intentionally not subject to a minimum length, case,
// digits or symbol rules. Blank passwords are only valid when login is off.
// This service binds to a configured LAN address, never 0.0.0.0.
type authConfig struct {
	Enabled  bool   `json:"enabled"`
	Password string `json:"password"`
}

// readPasswordFile returns the legacy password.txt value. Only one trailing
// line ending (LF, or CRLF left by a Windows editor) is not part of the password.
func readPasswordFile(b []byte) string {
	return strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
}

func loadAuthConfig(state, legacyPassword string) (authConfig, error) {
	data, err := os.ReadFile(filepath.Join(state, "auth.json"))
	if errors.Is(err, os.ErrNotExist) {
		// Upgrades of existing installations remain protected until explicitly
		// reconfigured. GUI first-time installers write auth.json themselves.
		return authConfig{Enabled: true, Password: legacyPassword}, nil
	}
	if err != nil {
		return authConfig{}, err
	}
	var raw struct {
		Enabled  *bool
		Password string
	}
	if err = json.Unmarshal(data, &raw); err != nil {
		return authConfig{}, err
	}
	if raw.Enabled == nil {
		return authConfig{}, errors.New("登录配置缺少启用状态")
	}
	cfg := authConfig{Enabled: *raw.Enabled, Password: raw.Password}
	if cfg.Enabled && cfg.Password == "" {
		return cfg, errors.New("已启用登录但未设置密码")
	}
	return cfg, nil
}

func storeAuthConfig(state string, cfg authConfig) error {
	if cfg.Enabled && cfg.Password == "" {
		return errors.New("开启密码登录时需要填写密码")
	}
	if err := os.MkdirAll(state, 0700); err != nil {
		return err
	}
	payload, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(state, ".auth-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err = tmp.Write(payload); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), filepath.Join(state, "auth.json")); err != nil {
		return err
	}
	return syncDirectory(state)
}
