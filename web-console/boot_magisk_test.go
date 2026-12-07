package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMagiskHookIsSyntacticallyValidAndDropsPrivileges(t *testing.T) {
	hook := magiskHookContents("/system/bin/su")
	cmd := exec.Command("sh", "-n")
	cmd.Stdin = strings.NewReader(hook)
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(string(out), e)
	}
	for _, needle := range []string{"-d -Z u:r:shell:s0 -g 2000 -G 3003 2000", "CapEff:", "CapPrm:", "CapInh:", "-boot-action magisk-run"} {
		if !strings.Contains(hook, needle) {
			t.Fatal("missing", needle)
		}
	}
	if strings.Index(hook, "CapEff:") >= strings.Index(hook, "exec /data/local/tmp/") {
		t.Fatal("exec precedes guard")
	}
}
func TestMagiskUnsupportedOnOrdinaryHost(t *testing.T) {
	if e := verifyMagiskShellIdentity(); e == nil {
		t.Fatal("unexpected ordinary host identity accepted")
	}
	if _, e := enableMagiskBoot(t.TempDir()); e == nil {
		t.Fatal("nonstandard path accepted")
	}
	if bootMagiskVersionSupported("3.0.5") || !bootMagiskVersionSupported("3.0.6") {
		t.Fatal("version boundary")
	}
}

func TestMagiskPendingIntentTracksUnfinishedHook(t *testing.T) {
	state := t.TempDir()
	if magiskBootTracked(state) {
		t.Fatal("fresh state tracked")
	}
	if e := os.WriteFile(filepath.Join(state, magiskIntent), []byte("v1\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if !magiskBootTracked(state) || magiskBootConfigured(state) {
		t.Fatal("pending treated as configured")
	}
	status, e := getBootStatus(state)
	if e != nil || !status.RootCleanup || status.RootConfigured {
		t.Fatal(status, e)
	}
}
func TestPackageInstallCancellationDoesNotHangOnWrapper(t *testing.T) {
	dir := t.TempDir()
	pm := filepath.Join(dir, "pm")
	if e := os.WriteFile(pm, []byte("#!/bin/sh\nsleep 30 &\nwait\n"), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if e := installPackageFile(ctx, "test.apk"); e == nil {
		t.Fatal("stalled installer succeeded")
	}
	if time.Since(start) > 4*time.Second {
		t.Fatal("pm cancellation hung")
	}
}

func TestLegacyMagiskHookRetainsPrivilegeGuard(t *testing.T) {
	hook := magiskHookVariant("/system/bin/su", "v1-legacy")
	if strings.Contains(hook, " -d ") || !strings.Contains(hook, "-Z u:r:shell:s0") {
		t.Fatal("legacy syntax mismatch")
	}
	for _, needle := range []string{"CapEff:", "CapPrm:", "CapInh:", "CapAmb:", "id -u", "id -g", "-boot-action magisk-run"} {
		if !strings.Contains(hook, needle) {
			t.Fatal(needle)
		}
	}
	cmd := exec.Command("sh", "-n")
	cmd.Stdin = strings.NewReader(hook)
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(string(b), e)
	}
	state := t.TempDir()
	if e := os.WriteFile(filepath.Join(state, magiskIntent), []byte("v1-legacy\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if !magiskLegacyHook(state) || magiskLegacyVersionSupported("3.0.7") || !magiskLegacyVersionSupported("3.0.8") {
		t.Fatal("legacy downgrade protection")
	}
	if e := os.WriteFile(filepath.Join(state, magiskMarker), []byte("v1-legacy\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if !magiskBootConfigured(state) {
		t.Fatal("legacy hook not recognized")
	}
}
