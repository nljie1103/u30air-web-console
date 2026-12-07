package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeviceAPKUsesSameMaintenanceLock(t *testing.T) {
	state, stage, bin := t.TempDir(), t.TempDir(), t.TempDir()
	marker := filepath.Join(bin, "called")
	t.Setenv("AWD_TEST_PM_MARKER", marker)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "pm"), []byte("#!/bin/sh\n[ \"$1\" = install ] && [ \"$2\" = -r ] && [ -f \"$3\" ] || exit 1\nprintf 'called' > \"$AWD_TEST_PM_MARKER\"\nprintf 'Success\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(stage, "payload.apk"))
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	w, err := z.Create("AndroidManifest.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write([]byte("test manifest")); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireMaintenance(state)
	if err != nil {
		t.Fatal(err)
	}
	var address string
	if err = executeDeploymentJob(state, stage, deploymentRequest{Operation: "apk"}, &address); err == nil {
		t.Fatal("APK crossed maintenance lock")
	}
	if _, err = os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("package manager was called while locked")
	}
	lock.Close()
	if err = executeDeploymentJob(state, stage, deploymentRequest{Operation: "apk"}, &address); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(marker); err != nil {
		t.Fatal("package manager not called", err)
	}
}

func TestFailedRecoveryRetainsOriginalSnapshot(t *testing.T) {
	state := t.TempDir()
	live := filepath.Join(state, "auth.json")
	original := []byte("original")
	if err := os.WriteFile(live, original, 0600); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireMaintenance(state)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	j, err := openTransaction(state, "auth", "", "", []string{"auth.json"})
	if err != nil {
		t.Fatal(err)
	}
	// A directory at the restore destination deterministically forces rename failure.
	if err = os.Remove(live); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(live, 0700); err != nil {
		t.Fatal(err)
	}
	if err = restoreTransaction(state, j); err == nil {
		t.Fatal("restore unexpectedly succeeded")
	}
	b, err := os.ReadFile(filepath.Join(state, j.Backup, "0"))
	if err != nil || string(b) != string(original) {
		t.Fatal("original backup lost", err)
	}
	if _, err = os.Stat(filepath.Join(state, recoveryFile)); err != nil {
		t.Fatal("recovery marker lost", err)
	}
	if err = recoveryClear(state); err == nil || !strings.Contains(err.Error(), "recovery") {
		t.Fatal("recovery marker not enforced", err)
	}
}

func TestLegacyStagingBlocksNewMutationWithoutDeletingFiles(t *testing.T) {
	for _, rel := range []string{"start.sh.next", "current.new", "releases/3.0.0/desktopd.next", "releases/3.0.0/desktopd.rollback"} {
		t.Run(rel, func(t *testing.T) {
			state, stage := t.TempDir(), t.TempDir()
			path := filepath.Join(state, rel)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("legacy"), 0600); err != nil {
				t.Fatal(err)
			}
			var addr string
			if err := executeDeploymentJob(state, stage, deploymentRequest{Operation: "uninstall"}, &addr); err == nil || !strings.Contains(err.Error(), "legacy") {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != "legacy" {
				t.Fatal("legacy data modified", err)
			}
			if _, err = os.Stat(filepath.Join(state, recoveryFile)); !os.IsNotExist(err) {
				t.Fatal("new journal created", err)
			}
		})
	}
}
