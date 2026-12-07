package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type release struct {
	Version string
	Notes   string
	URL     string
	Digest  string
}

func newer(a, b string) bool {
	parse := func(v string) [3]int {
		v = strings.TrimPrefix(v, "v")
		p := strings.Split(v, ".")
		o := [3]int{}
		if len(p) != 3 {
			return o
		}
		for i := 0; i < 3; i++ {
			o[i], _ = strconv.Atoi(p[i])
		}
		return o
	}
	x, y := parse(a), parse(b)
	for i := 0; i < 3; i++ {
		if x[i] > y[i] {
			return true
		}
		if x[i] < y[i] {
			return false
		}
	}
	return false
}
func fetchRelease(ctx context.Context, c *http.Client) (release, error) {
	u := "https://api.github.com/repos/" + repo + "/releases/latest"
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Android-Web-Desktop/"+version)
	resp, err := c.Do(req)
	if err != nil {
		return release{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return release{}, fmt.Errorf("GitHub HTTP %d", resp.StatusCode)
	}
	var data struct {
		Tag    string `json:"tag_name"`
		Body   string `json:"body"`
		Assets []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&data); err != nil {
		return release{}, err
	}
	if !releaseTagRe.MatchString(data.Tag) {
		return release{}, errors.New("Release 版本号无效")
	}
	rel := release{Version: strings.TrimPrefix(data.Tag, "v"), Notes: data.Body}
	if len(rel.Notes) > 8000 {
		rel.Notes = rel.Notes[:8000]
	}
	for _, asset := range data.Assets {
		if asset.Name == assetName {
			rel.URL = asset.URL
			rel.Digest = asset.Digest
			break
		}
	}
	if rel.URL == "" {
		return release{}, errors.New("Release 缺少 Android ARM64 安装包")
	}
	parsed, err := url.Parse(rel.URL)
	if err != nil || parsed.Scheme != "https" || parsed.Host != "github.com" || !strings.HasPrefix(parsed.Path, "/"+repo+"/releases/download/") {
		return release{}, errors.New("下载来源不合法")
	}
	if len(rel.Digest) != 71 || !strings.HasPrefix(rel.Digest, "sha256:") {
		return release{}, errors.New("缺少安装包 SHA256 摘要")
	}
	if _, err := hex.DecodeString(strings.TrimPrefix(rel.Digest, "sha256:")); err != nil {
		return release{}, errors.New("SHA256 摘要格式不正确")
	}
	return rel, nil
}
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
	req, err := http.NewRequestWithContext(ctx, "GET", rel.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Android-Web-Desktop/"+version)
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("安装包下载失败 (HTTP %d)", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxPackageSize+1))
	if err != nil {
		return err
	}
	if len(b) > maxPackageSize {
		return errors.New("安装包超过大小限制")
	}
	got := sha256.Sum256(b)
	want := strings.TrimPrefix(rel.Digest, "sha256:")
	if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(got[:])), []byte(want)) != 1 {
		return errors.New("SHA256 校验失败")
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
