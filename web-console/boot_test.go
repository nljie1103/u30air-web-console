package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBootDefaultsOffAndRequiresSetup(t *testing.T) {
	state := t.TempDir()
	got, err := getBootStatus(state)
	if err != nil || got.Enabled || got.Prepared || got.Restored {
		t.Fatal(got, err)
	}
	if _, err = setBootConfig(state, true); err == nil {
		t.Fatal("enabled without a prepared helper")
	}
	if _, err = os.Stat(filepath.Join(state, "boot.json")); !os.IsNotExist(err) {
		t.Fatal("failed enable changed config")
	}
	if _, err = setBootConfig(state, false); err != nil {
		t.Fatal(err)
	}
	cfg, err := readBootConfig(state)
	if err != nil || cfg.Enabled {
		t.Fatal(cfg, err)
	}
}

func TestBootAPIAuthorizationAndSharedConfig(t *testing.T) {
	state := t.TempDir()
	a := &app{addr: "192.168.0.1:8765", state: state, password: "test", secret: randomBytes(32)}
	handler := a.handler()
	request := func(method, body, cookie, origin string, header bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+a.addr+"/api/boot/config", strings.NewReader(body))
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "awd-session", Value: cookie})
		}
		if header {
			r.Header.Set("X-Desktop-Action", "1")
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := request("GET", "", "", "", false); w.Code != 401 {
		t.Fatal(w.Code)
	}
	cookie := a.cookieValue()
	if w := request("POST", `{"enabled":false}`, cookie, "http://evil.invalid", true); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := request("POST", `{"enabled":false}`, cookie, "", false); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := request("POST", `{"enabled":true}`, cookie, "http://"+a.addr, true); w.Code != 400 {
		t.Fatal(w.Code, w.Body)
	}
	if err := writeBootConfig(state, bootConfig{Enabled: true, Address: "192.168.0.1:8765"}); err != nil {
		t.Fatal(err)
	}
	if w := request("GET", "", cookie, "", false); w.Code != 200 {
		t.Fatal(w.Code)
	}
	lock, err := acquireMaintenance(state)
	if err != nil {
		t.Fatal(err)
	}
	if w := request("POST", `{"enabled":false}`, cookie, "http://"+a.addr, true); w.Code == 200 {
		t.Fatal("write while locked")
	}
	lock.Close()
	w := request("POST", `{"enabled":false}`, cookie, "http://"+a.addr, true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	var result bootStatus
	if err = json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Enabled {
		t.Fatal(result, err)
	}
	cfg, err := readBootConfig(state)
	if err != nil || cfg.Enabled {
		t.Fatal(cfg, err)
	}
}

func TestBootResultDoesNotClaimSameBootRecovery(t *testing.T) {
	state := t.TempDir()
	id := bootID()
	if id == "" {
		t.Skip("kernel boot ID unavailable")
	}
	cfg := bootConfig{Enabled: true, Address: "192.168.0.1:8765", EnabledBootID: id}
	if err := writeBootConfig(state, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := recordBootResult(state, cfg, "started"); err != nil {
		t.Fatal(err)
	}
	status, err := getBootStatus(state)
	if err != nil || status.Restored {
		t.Fatal(status, err)
	}
}

func TestDisableCancelsPendingBootRequest(t *testing.T) {
	state := t.TempDir()
	if err := writeBootConfig(state, bootConfig{Pending: true}); err != nil {
		t.Fatal(err)
	}
	status, err := getBootStatus(state)
	if err != nil || status.Enabled || !status.Pending {
		t.Fatal(status, err)
	}
	status, err = setBootConfig(state, false)
	if err != nil || status.Enabled || status.Pending {
		t.Fatal(status, err)
	}
	cfg, err := readBootConfig(state)
	if err != nil || cfg.Pending || cfg.Enabled {
		t.Fatal(cfg, err)
	}
}
