package main

import (
	"errors"
	"sync"
)

type authState struct {
	mu       sync.RWMutex
	disabled bool
	password string
}

func (a *app) authEnabled() bool {
	a.auth.mu.RLock()
	defer a.auth.mu.RUnlock()
	return !a.auth.disabled
}

func (a *app) currentPassword() string {
	a.auth.mu.RLock()
	defer a.auth.mu.RUnlock()
	if a.auth.password != "" {
		return a.auth.password
	}
	return a.password // compatibility for tests and previous initial config
}

func (a *app) setAuthConfig(enabled bool, newPassword string) error {
	a.auth.mu.Lock()
	defer a.auth.mu.Unlock()
	current := a.auth.password
	if current == "" {
		current = a.password
	}
	// Keeping an enabled password without typing it again is convenient,
	// but turning a passwordless service on requires a fresh password.
	if enabled && newPassword == "" {
		if a.auth.disabled {
			return errors.New("开启密码时，请输入新密码")
		}
		newPassword = current
	}
	if !enabled {
		newPassword = current
	}
	cfg := authConfig{Enabled: enabled, Password: newPassword}
	if err := storeAuthConfig(a.state, cfg); err != nil {
		return err
	}
	a.auth.password = cfg.Password
	a.auth.disabled = !enabled
	a.sessions.revokeAll() // every password setting change signs all browsers out
	return nil
}
