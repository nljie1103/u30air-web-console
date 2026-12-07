package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
)

var jobName = regexp.MustCompile("^\\.awd-job-[A-Za-z0-9]{8,64}$")

func validateJobDirectory(state, stage string) error {
	if !filepath.IsAbs(stage) || filepath.Clean(stage) != stage ||
		filepath.Dir(stage) != filepath.Dir(state) || !jobName.MatchString(filepath.Base(stage)) {
		return errors.New("invalid private device job directory")
	}
	info, err := os.Lstat(stage)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("device job directory is not private")
	}
	return nil
}

func submitDeviceJob(state, stage string) error {
	if err := validateJobDirectory(state, stage); err != nil {
		return err
	}
	if _, err := readDeploymentRequest(stage); err != nil {
		return err
	}
	// Only the submitting command can claim this private directory.
	claim, err := os.OpenFile(filepath.Join(stage, "submitted"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	claim.Close()
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(filepath.Join(stage, "job.log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	cmd := exec.Command(executable, "-run-job", stage, "-state-dir", state)
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func runDeviceJob(state, stage string) error {
	if err := validateJobDirectory(state, stage); err != nil {
		return err
	}
	claim, err := os.OpenFile(filepath.Join(stage, "running"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	claim.Close()
	req, err := readDeploymentRequest(stage)
	// The submitted request may contain a custom password. It must not
	// remain in a completed job directory or appear in an error/log.
	if e := os.Remove(filepath.Join(stage, "request.json")); e != nil && err == nil {
		err = e
	}
	var address string
	if err == nil {
		err = executeDeploymentJob(state, stage, req, &address)
	}
	result := struct {
		OK      bool   `json:"ok"`
		Address string `json:"address,omitempty"`
		Error   string `json:"error,omitempty"`
	}{OK: err == nil, Address: address}
	if err != nil {
		result.Error = err.Error()
	}
	data, e := json.Marshal(result)
	if e != nil {
		return e
	}
	if e = durableWrite(filepath.Join(stage, "result.json"), data, 0600); e != nil {
		return e
	}
	return err
}

func waitDeviceJob(state, stage string) error {
	if err := validateJobDirectory(state, stage); err != nil {
		return err
	}
	return waitForJobResult(stage, 210*time.Second)
}

// The ordinary daemon and the smaller host-bundled tool share these entry
// points and exactly the same device-side transaction implementation.
func handleJobCommand(state, submit, run, wait string) (bool, error) {
	count := 0
	for _, s := range []string{submit, run, wait} {
		if s != "" {
			count++
		}
	}
	if count == 0 {
		return false, nil
	}
	if count != 1 {
		return true, errors.New("one job action is required")
	}
	if submit != "" {
		return true, submitDeviceJob(state, submit)
	}
	if run != "" {
		return true, runDeviceJob(state, run)
	}
	if wait != "" {
		return true, waitDeviceJob(state, wait)
	}
	return true, fmt.Errorf("unknown device job action")
}
