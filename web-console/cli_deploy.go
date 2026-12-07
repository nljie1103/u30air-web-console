package main

import (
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
)

// Host CLI scripts only stage files. The device runs one shared transaction,
// which also allows recovery to proceed if the host ADB connection disappears.
func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst+".part", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer os.Remove(dst + ".part")
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Chmod(mode)
	}
	if err == nil {
		err = out.Sync()
	}
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(dst+".part", dst); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func runningEndpoint(id serviceIdentity) (string, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", id.PID))
	if err != nil {
		return "", err
	}
	args := strings.Split(string(b), "\x00")
	if len(args) < 5 || args[1] != "-listen" {
		return "", errors.New("invalid old service arguments")
	}
	host, port, err := net.SplitHostPort(args[2])
	ip := net.ParseIP(host)
	n, e := strconv.Atoi(port)
	if err != nil || e != nil || ip == nil || ip.To4() == nil || !ip.IsPrivate() || n < 1024 || n > 65535 {
		return "", errors.New("invalid old listener")
	}
	return args[2], nil
}

func launchManaged(state, addr string, lock *os.File) (*exec.Cmd, error) {
	// No stale readiness port may survive the preceding service instance.
	if err := os.Remove(filepath.Join(state, "health.port")); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	out, err := os.OpenFile(filepath.Join(state, "server.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer out.Close()
	cmd := exec.Command(filepath.Join(state, "current"), "-listen", addr, "-state-dir", state)
	rel, err := os.Readlink(filepath.Join(state, "current"))
	if err != nil || !releasePathRE.MatchString(rel) {
		return nil, errors.New("invalid launch target")
	}
	if modernService(releaseVersion(rel)) {
		if lock == nil {
			return nil, errors.New("missing startup maintenance lock")
		}
		cmd.ExtraFiles = []*os.File{lock}
		cmd.Env = append(os.Environ(), "AWD_MANAGED_START_FD=3")
	}
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

func symlinkSwap(state, target string) error {
	curr := filepath.Join(state, "current")
	next := curr + ".new"
	_ = os.Remove(next)
	if err := os.Symlink(target, next); err != nil {
		return err
	}
	return os.Rename(next, curr)
}
