package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/shogo82148/androidbinary"
	"github.com/shogo82148/androidbinary/apk"
	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

// maxInstalledAPKBytes bounds installed APKs parsed for labels and icons;
// maxAPKSize (apk.go) is the separate limit for web uploads.
const maxInstalledAPKBytes int64 = 600 << 20
const maxIconBytes = 160 << 10
const appMetadataLifetime = 10 * time.Minute
const iconlessMetadataLifetime = 5 * time.Minute

// iconSize matches the native icon reader, and is sharp on 2x screens where
// the app list shows icons at 36 CSS pixels.
const iconSize = 96

type appMetadata struct {
	Package string
	Label   string
	HasIcon bool
	Icon    []byte
	Checked time.Time
}

type metadataStore struct {
	mu         sync.Mutex
	items      map[string]appMetadata
	limit      chan struct{}
	generation uint64
}

func (m *metadataStore) get(ctx context.Context, state, pkg string) appMetadata {
	fallback := appMetadata{Package: pkg, Label: pkg, Checked: time.Now()}
	if !packageRe.MatchString(pkg) {
		return fallback
	}
	m.mu.Lock()
	if cached, ok := m.items[pkg]; ok && time.Since(cached.Checked) < metadataLifetime(cached) {
		m.mu.Unlock()
		return cached
	}
	if m.limit == nil {
		m.limit = make(chan struct{}, 3)
	}
	limit := m.limit
	m.mu.Unlock()

	select {
	case limit <- struct{}{}:
		defer func() { <-limit }()
	case <-ctx.Done():
		return fallback
	}

	m.mu.Lock()
	if cached, ok := m.items[pkg]; ok && time.Since(cached.Checked) < metadataLifetime(cached) {
		m.mu.Unlock()
		return cached
	}
	generation := m.generation
	m.mu.Unlock()
	result, err := nativeAppMetadata(ctx, state, pkg)
	if err != nil {
		result = fallback
		if path, pathErr := appAPKPath(ctx, pkg, runWith); pathErr == nil {
			result = parseAPKMetadata(pkg, path)
		} else if ctx.Err() != nil {
			// The caller gave up; this is not a fact about the app, so it
			// is not cached.
			return fallback
		}
	}
	result.Checked = time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if generation != m.generation {
		return result
	}
	if m.items == nil {
		m.items = make(map[string]appMetadata)
	}
	if len(m.items) >= maxCachedApps {
		for key, item := range m.items {
			if time.Since(item.Checked) >= metadataLifetime(item) {
				delete(m.items, key)
			}
		}
		if len(m.items) >= maxCachedApps {
			m.items = make(map[string]appMetadata)
		}
	}
	// Results without an icon are cached too. v3.0.x kept them for only 30
	// seconds (and failures not at all), so apps whose resources cannot be
	// read were parsed again on every one-minute app-list refresh.
	m.items[pkg] = result
	return result
}

const maxCachedApps = 2 * maxListedApps

func metadataLifetime(meta appMetadata) time.Duration {
	if !meta.HasIcon {
		return iconlessMetadataLifetime
	}
	return appMetadataLifetime
}

func (m *metadataStore) invalidate() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.items = nil
	m.generation++
}

func appAPKPath(ctx context.Context, pkg string, run androidCommand) (string, error) {
	if !packageRe.MatchString(pkg) {
		return "", errors.New("invalid package")
	}
	output, err := run(ctx, "/system/bin/pm", "path", pkg)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(output, "\n") {
		if !strings.HasPrefix(line, "package:") {
			continue
		}
		path := strings.TrimSpace(strings.TrimPrefix(line, "package:"))
		if filepath.IsAbs(path) && filepath.Clean(path) == path && strings.HasSuffix(path, ".apk") &&
			(strings.HasPrefix(path, "/data/app/") || strings.HasPrefix(path, "/system/app/") ||
				strings.HasPrefix(path, "/product/app/") || strings.HasPrefix(path, "/system/priv-app/")) {
			return path, nil
		}
	}
	return "", errors.New("installed APK path is inaccessible")
}

func parseAPKMetadata(pkg, path string) (result appMetadata) {
	result = appMetadata{Package: pkg, Label: pkg}
	// Malformed application resources must not crash the web desktop daemon.
	defer func() {
		if recover() != nil {
			result = appMetadata{Package: pkg, Label: pkg}
		}
	}()
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > maxInstalledAPKBytes {
		return
	}
	// Do not let an installed but malformed APK force excessive allocations
	// when parsing AndroidManifest.xml or the compiled resource table.
	if !apkResourcesWithinLimits(path) {
		return
	}
	packageFile, err := apk.OpenFile(path)
	if err != nil {
		return
	}
	defer packageFile.Close()
	if packageFile.PackageName() != pkg {
		return
	}
	if name, err := packageFile.Label(nil); err == nil {
		name = strings.TrimSpace(name)
		if name != "" && len([]rune(name)) <= 90 {
			result.Label = name
		}
	}
	icon, err := packageFile.Icon(nil)
	if err != nil || icon == nil {
		// Ask the resource table for pre-adaptive launcher variants. This
		// also works when AAPT has renamed every raster file (res/FS.png).
		for _, density := range []uint16{480, 320, 640, 160} {
			icon, err = packageFile.Icon(&androidbinary.ResTableConfig{SDKVersion: 25, Density: density})
			if err == nil && icon != nil {
				break
			}
		}
	}
	if icon == nil {
		// Adaptive icons are often XML backed, with a raster fallback in
		// another density. Prefer the manifest's actual resource name.
		iconResource, _ := packageFile.Manifest().App.Icon.WithResTableConfig(nil).String()
		stem := strings.TrimSuffix(filepath.Base(iconResource), filepath.Ext(iconResource))
		icon = fallbackRasterIcon(path, stem)
	}
	if icon == nil {
		return
	}
	b := iconPNG(icon)
	if len(b) > 0 && len(b) <= maxIconBytes {
		result.Icon = b
		result.HasIcon = true
	}
	return
}

func apkResourcesWithinLimits(path string) bool {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return false
	}
	defer zr.Close()
	hasManifest, hasResources := false, false
	for _, f := range zr.File {
		switch f.Name {
		case "AndroidManifest.xml":
			hasManifest = f.UncompressedSize64 > 0 && f.UncompressedSize64 < 4<<20
		case "resources.arsc":
			hasResources = f.UncompressedSize64 > 0 && f.UncompressedSize64 < 24<<20
		}
	}
	return hasManifest && hasResources
}

func iconPNG(img image.Image) []byte {
	bounds := img.Bounds()
	if bounds.Dx() < 1 || bounds.Dy() < 1 || bounds.Dx() > maxIconSide || bounds.Dy() > maxIconSide {
		return nil
	}
	// Keep the aspect ratio and centre the icon on a transparent square. A
	// smooth Catmull-Rom filter replaces v3.0.x nearest-neighbour sampling,
	// which made downscaled launcher icons look jagged.
	dest := image.NewNRGBA(image.Rect(0, 0, iconSize, iconSize))
	w, h := iconSize, iconSize
	if bounds.Dx() > bounds.Dy() {
		h = max(1, bounds.Dy()*iconSize/bounds.Dx())
	} else if bounds.Dy() > bounds.Dx() {
		w = max(1, bounds.Dx()*iconSize/bounds.Dy())
	}
	x0, y0 := (iconSize-w)/2, (iconSize-h)/2
	draw.CatmullRom.Scale(dest, image.Rect(x0, y0, x0+w, y0+h), img, bounds, draw.Over, nil)
	var output bytes.Buffer
	if png.Encode(&output, dest) != nil {
		return nil
	}
	return output.Bytes()
}

const maxIconSide = 4096

// decodeIconBounded reads only the image header first, so a resource that
// claims enormous dimensions is rejected before any pixel buffer is allocated.
func decodeIconBounded(data []byte, webpFormat bool) image.Image {
	var cfg image.Config
	var err error
	if webpFormat {
		cfg, err = webp.DecodeConfig(bytes.NewReader(data))
	} else {
		cfg, _, err = image.DecodeConfig(bytes.NewReader(data))
	}
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxIconSide || cfg.Height > maxIconSide {
		return nil
	}
	var img image.Image
	if webpFormat {
		img, err = webp.Decode(bytes.NewReader(data))
	} else {
		img, _, err = image.Decode(bytes.NewReader(data))
	}
	if err != nil {
		return nil
	}
	return img
}

func fallbackRasterIcon(path, preferredStem string) image.Image {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil
	}
	defer zr.Close()
	// Adaptive XML icons can be used as a fallback if the same APK also
	// bundles a launcher PNG/WebP for legacy-density devices.
	targets := []string{}
	if preferredStem != "" && preferredStem != "." && preferredStem != "/" {
		targets = append(targets, preferredStem+".png", preferredStem+".webp",
			preferredStem+"_foreground.png", preferredStem+"_foreground.webp")
	}
	targets = append(targets, "ic_launcher.png", "ic_launcher.webp", "icon.png", "icon.webp")
	for _, target := range targets {
		var best *zip.File
		for _, file := range zr.File {
			name := file.Name
			if !strings.HasPrefix(name, "res/mipmap-") && !strings.HasPrefix(name, "res/mipmap/") &&
				!strings.HasPrefix(name, "res/drawable-") && !strings.HasPrefix(name, "res/drawable/") {
				continue
			}
			if strings.ToLower(filepath.Base(name)) != target || file.UncompressedSize64 > 3<<20 {
				continue
			}
			if best == nil || strings.Contains(name, "xxxhdpi") ||
				(strings.Contains(name, "xxhdpi") && !strings.Contains(best.Name, "xxxhdpi")) {
				best = file
			}
		}
		if best == nil {
			continue
		}
		rc, err := best.Open()
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(rc, 3<<20))
		_ = rc.Close()
		if err != nil {
			continue
		}
		if img := decodeIconBounded(data, strings.HasSuffix(target, ".webp")); img != nil {
			return img
		}
	}
	return nil
}
