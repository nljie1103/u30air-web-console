package main

import (
	"encoding/json"
	"errors"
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

func TestBootMethodLegacyAndUnenrolledMagisk(t *testing.T) {
	state := t.TempDir()
	if err := os.WriteFile(filepath.Join(state, "boot.json"), []byte(`{"enabled":false,"address":""}`), 0600); err != nil {
		t.Fatal(err)
	}
	c, e := readBootConfig(state)
	if e != nil || c.Method != "adb" {
		t.Fatal(c, e)
	}
	original, _ := os.ReadFile(filepath.Join(state, "boot.json"))
	if _, e = requestBootMethod(state, "magisk"); e == nil {
		t.Fatal("unsupported host should reject both methods")
	}
	if _, e = requestBootMethod(state, "anything"); e == nil {
		t.Fatal("unknown mode accepted")
	}
	after, _ := os.ReadFile(filepath.Join(state, "boot.json"))
	if string(original) != string(after) {
		t.Fatal("failed enrollment modified state")
	}
	if e = os.WriteFile(filepath.Join(state, "boot.json"), []byte(`{"method":"unknown"}`), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = readBootConfig(state); e == nil {
		t.Fatal("invalid method accepted")
	}
}
func TestBootWrongMethodDoesNotLaunch(t *testing.T) {
	state := t.TempDir()
	if e := os.Symlink("releases/3.0.6/desktopd", filepath.Join(state, "current")); e != nil {
		t.Fatal(e)
	}
	// A dangling current is rejected before execution, so use an inert file.
	if e := os.Remove(filepath.Join(state, "current")); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(state, "current"), []byte("not executable"), 0600); e != nil {
		t.Fatal(e)
	}
	for _, method := range []string{"adb", "magisk"} {
		cfg := bootConfig{Method: method, Enabled: true, Address: "192.168.0.1:8765"}
		if e := writeBootConfig(state, cfg); e != nil {
			t.Fatal(e)
		}
		action := "run"
		if method == "adb" {
			action = "magisk-run"
		}
		got, e := runBootAction(state, action)
		if e != nil || got.(map[string]string)["result"] != "disabled" {
			t.Fatal(got, e)
		}
	}
}

func TestAutoBootPriorityAndFallback(t *testing.T) {
	for _, mode := range []string{"root", "no-root", "denied", "both-fail"} {
		t.Run(mode, func(t *testing.T) {
			state := t.TempDir()
			old := bootConfig{Method: "magisk", Enabled: true, Address: "192.168.0.1:8765"}
			if e := writeBootConfig(state, old); e != nil {
				t.Fatal(e)
			}
			before, _ := os.ReadFile(filepath.Join(state, "boot.json"))
			order := []string{}
			root := func(state string) (bootStatus, error) {
				order = append(order, "root")
				if mode == "root" {
					return bootStatus{Method: "magisk", Enabled: true, Prepared: true}, nil
				}
				// Simulate a failed root transaction that left partial configuration.
				if e := writeBootConfig(state, bootConfig{Method: "magisk"}); e != nil {
					t.Fatal(e)
				}
				return bootStatus{}, errors.New(mode)
			}
			adb := func(state string, force bool) (bootStatus, error) {
				order = append(order, "adb")
				c, e := readBootConfig(state)
				if e != nil || c.Method != "adb" || c.Enabled || !c.Fallback || c.RootReason != mode || !force {
					t.Fatal(c, e, force)
				}
				if mode == "both-fail" {
					return bootStatus{}, errors.New("ADB unavailable")
				}
				c.Pending = true
				if e = writeBootConfig(state, c); e != nil {
					t.Fatal(e)
				}
				return bootStatus{Method: "adb", Pending: true, Fallback: true}, nil
			}
			got, e := autoBootEnableWith(state, true, root, adb)
			if mode == "root" {
				if e != nil || got.Method != "magisk" || len(order) != 1 {
					t.Fatal(got, e, order)
				}
				return
			}
			if strings.Join(order, ",") != "root,adb" {
				t.Fatal(order)
			}
			if mode == "both-fail" {
				after, _ := os.ReadFile(filepath.Join(state, "boot.json"))
				if e == nil || string(before) != string(after) {
					t.Fatal(e, string(after))
				}
				return
			}
			if e != nil || got.Method != "adb" || !got.Pending || !got.Fallback || got.Enabled {
				t.Fatal(got, e)
			}
		})
	}
}
