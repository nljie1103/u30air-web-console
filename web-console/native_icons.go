package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

func parseNativeIcon(pkg string, output []byte) (appMetadata, error) {
	for _, line := range bytes.Split(output, []byte{'\n'}) {
		fields := strings.Split(strings.TrimSpace(string(line)), "\t")
		if len(fields) != 3 || fields[0] != "AWD_ICON_V1" {
			continue
		}
		if len(fields[1]) > 1024 || len(fields[2]) > maxIconBytes*2 {
			return appMetadata{}, errors.New("oversized native icon")
		}
		label, e := base64.StdEncoding.DecodeString(fields[1])
		if e != nil || !utf8.Valid(label) {
			return appMetadata{}, errors.New("invalid native label")
		}
		data, e := base64.StdEncoding.DecodeString(fields[2])
		if e != nil || len(data) > maxIconBytes {
			return appMetadata{}, errors.New("invalid native icon")
		}
		config, e := png.DecodeConfig(bytes.NewReader(data))
		if e != nil || config.Width != iconSize || config.Height != iconSize {
			return appMetadata{}, errors.New("invalid native icon size")
		}
		if _, e = png.Decode(bytes.NewReader(data)); e != nil {
			return appMetadata{}, e
		}
		name := strings.TrimSpace(string(label))
		if name == "" || utf8.RuneCountInString(name) > 90 {
			name = pkg
		}
		return appMetadata{Package: pkg, Label: name, Icon: data, HasIcon: true}, nil
	}
	return appMetadata{}, errors.New("native icon not available")
}

// iconReaderJar writes the embedded DEX helper once per process, under a
// content-addressed name, instead of creating and deleting a temporary copy for
// every app in the list. Android 14+ requires dynamically loaded code to be
// read-only, so the file is 0400 and its content is verified before reuse.
var iconReader struct {
	once sync.Once
	path string
	err  error
}

func iconReaderJar(state string) (string, error) {
	iconReader.once.Do(func() {
		sum := sha256.Sum256(nativeIconDEX)
		name := "icon-reader-" + hex.EncodeToString(sum[:8]) + ".jar"
		path := filepath.Join(state, name)
		// Remove copies left by older binaries or interrupted v3.0.x calls.
		if old, _ := filepath.Glob(filepath.Join(state, "icon-reader-*.jar")); len(old) > 0 {
			for _, f := range old {
				if filepath.Base(f) != name {
					_ = os.Remove(f)
				}
			}
		}
		if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, nativeIconDEX) {
			iconReader.path = path
			return
		}
		_ = os.Remove(path)
		if err := durableWrite(path, nativeIconDEX, 0400); err != nil {
			iconReader.err = err
			return
		}
		iconReader.path = path
	})
	return iconReader.path, iconReader.err
}

func nativeAppMetadata(ctx context.Context, state, pkg string) (appMetadata, error) {
	if len(nativeIconDEX) == 0 || !packageRe.MatchString(pkg) {
		return appMetadata{}, errors.New("native icon reader unavailable")
	}
	jar, err := iconReaderJar(state)
	if err != nil {
		return appMetadata{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/system/bin/app_process", "/system/bin", "org.jiuliu.awd.IconReader", pkg)
	cmd.Env = append(os.Environ(), "CLASSPATH="+jar)
	out, err := cmd.Output()
	if err != nil {
		return appMetadata{}, err
	}
	return parseNativeIcon(pkg, out)
}
