package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeIconResponse(t *testing.T) {
	var out bytes.Buffer
	if err := png.Encode(&out, image.NewRGBA(image.Rect(0, 0, 96, 96))); err != nil {
		t.Fatal(err)
	}
	encode := base64.StdEncoding.EncodeToString
	line := "system log\nAWD_ICON_V1\t" + encode([]byte("测试应用")) + "\t" + encode(out.Bytes()) + "\n"
	meta, err := parseNativeIcon("com.example.test", []byte(line))
	if err != nil || !meta.HasIcon || meta.Label != "测试应用" {
		t.Fatal(meta, err)
	}
	for _, bad := range []string{"", "AWD_ICON_V1\tinvalid\tinvalid", "AWD_ICON_V1\tYQ==\tYWJj"} {
		if _, err := parseNativeIcon("com.example.test", []byte(bad)); err == nil {
			t.Fatal("accepted bad helper output")
		}
	}
	// Iconless results are cached for minutes, not seconds (v3.0.x re-parsed
	// them on every app-list refresh), but still expire sooner than icons.
	// Installs, uninstalls and the refresh button invalidate the cache.
	if l := metadataLifetime(appMetadata{}); l < time.Minute || l >= metadataLifetime(appMetadata{HasIcon: true}) {
		t.Fatal("unexpected iconless lifetime", l)
	}
	var cache metadataStore
	cache.items = map[string]appMetadata{"com.example.test": meta}
	cache.invalidate()
	if len(cache.items) != 0 {
		t.Fatal("stale cache")
	}
}

func TestIconReaderJarWrittenOnce(t *testing.T) {
	state := t.TempDir()
	saved := nativeIconDEX
	nativeIconDEX = []byte("dex payload")
	defer func() { nativeIconDEX = saved }()
	stale := filepath.Join(state, "icon-reader-old.jar")
	if err := os.WriteFile(stale, []byte("old"), 0400); err != nil {
		t.Fatal(err)
	}
	path, err := iconReaderJar(state)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0400 {
		t.Fatal("helper must be read-only for Android 14+", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("stale helper copy kept")
	}
	again, _ := iconReaderJar(state)
	if again != path {
		t.Fatal("helper rewritten per lookup")
	}
}
