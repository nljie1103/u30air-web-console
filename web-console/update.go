package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func unpackBinary(data []byte) ([]byte, error) {
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	for _, f := range r.File {
		if f.Name != "desktopd" {
			continue
		}
		if f.UncompressedSize64 == 0 || f.UncompressedSize64 > 20<<20 {
			return nil, errors.New("可执行文件大小不合法")
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(rc, 20<<20+1))
		rc.Close()
		if err != nil || len(b) == 0 || len(b) > 20<<20 {
			return nil, errors.New("可执行文件超出限制")
		}
		if len(b) < 4 || string(b[:4]) != "\x7fELF" {
			return nil, errors.New("不是有效的 ELF 程序")
		}
		return b, nil
	}
	return nil, errors.New("ZIP 不包含 desktopd")
}
func (a *app) install(ctx context.Context, rel release, request *http.Request) error {
	lock, err := acquireWriteMaintenance(a.state)
	if err != nil {
		return errors.New("服务正在维护")
	}
	defer lock.Close()
	if !a.authed(request) {
		return errors.New("登录状态已变化")
	}
	previous, err := os.Readlink(filepath.Join(a.state, "current"))
	if err != nil || !releasePathRE.MatchString(previous) {
		return errors.New("未找到当前安装版本；请先执行一次安装器")
	}
	parent, err := readServiceIdentity(a.state)
	if err != nil || parent.PID != os.Getpid() || parent.Exe != filepath.Join(a.state, previous) {
		return errors.New("当前服务身份无法确认，取消更新")
	}
	b, err := a.fetchVerifiedPackage(ctx, rel)
	if err != nil {
		return err
	}
	binary, err := unpackBinary(b)
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(a.state), ".awd-job-web")
	if err != nil {
		return err
	}
	handedOff := false
	defer func() {
		if !handedOff {
			_ = os.RemoveAll(stage)
		}
	}()
	if err = durableWrite(filepath.Join(stage, "desktopd"), binary, 0700); err != nil {
		return err
	}
	for _, name := range []string{"start.sh", "stop.sh"} {
		if err = copyFile(filepath.Join(a.state, name), filepath.Join(stage, name), 0700); err != nil {
			return err
		}
	}
	oldbin := filepath.Join(a.state, previous)
	if _, err = os.Stat(oldbin); err != nil {
		return errors.New("找不到旧版本，更新已取消")
	}
	out, err := os.OpenFile(filepath.Join(a.state, "update.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	cmd := exec.Command(oldbin, "-update-helper", "-update-stage", stage, "-previous", previous, "-expected", rel.Version, "-listen", a.addr, "-state-dir", a.state, "-parent-pid", strconv.Itoa(parent.PID), "-parent-start", parent.Start)
	cmd.ExtraFiles = []*os.File{lock}
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		_ = out.Close()
		return err
	}
	_ = out.Close()
	handedOff = true
	// Reap the specific helper. If it exits before replacing this daemon,
	// the same live instance must be able to retry once the flock releases.
	go func() {
		err := cmd.Wait()
		_ = os.RemoveAll(stage)
		if err != nil {
			log.Printf("update helper exited: %v", err)
		}
		a.updater.Lock()
		a.updating = false
		a.updater.Unlock()
	}()
	return nil
}
func updateHelper(addr, state, previous, expected, stage string, parentPID int, parentStart string) {
	lock := os.NewFile(3, "update.lock")
	if lock == nil {
		log.Println("missing maintenance lock")
		return
	}
	defer lock.Close()
	unix.CloseOnExec(int(lock.Fd()))
	held, err := lock.Stat()
	actual, actualErr := os.Stat(filepath.Join(state, "update.lock"))
	if err != nil || actualErr != nil || !os.SameFile(held, actual) || unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		log.Println("invalid maintenance lock")
		return
	}
	if err := validateJobDirectory(state, stage); err != nil {
		log.Println(err)
		return
	}
	defer os.RemoveAll(stage)
	if !releasePathRE.MatchString(previous) || !releaseTagRe.MatchString("v"+expected) || parentStart == "" {
		return
	}
	parent := serviceIdentity{PID: parentPID, Start: parentStart, Exe: filepath.Join(state, previous)}
	time.Sleep(3 * time.Second)
	id, err := readServiceIdentity(state)
	if err != nil || id != parent {
		log.Println("parent changed")
		return
	}
	if err := recoveryClear(state); err != nil {
		log.Println(err)
		return
	}
	if err := deployTransaction(state, stage, deploymentRequest{Operation: "deploy", Version: expected, Address: addr}, lock); err != nil {
		log.Println("更新失败:", err)
		return
	}
	log.Println("更新完成:", expected)
}
