package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type release struct {
	Version string
	Notes   string
	URL     string
	Digest  string
	SigURL  string // optional detached Ed25519 signature of the ZIP
}

// The trusted signing keys are compiled into the binary, so a compromised
// release page or GitHub account cannot replace them.
//
//go:embed release-signing.pub
var embeddedSigningKeys string

var errRateLimited = errors.New("GitHub 请求次数已达上限，请稍后重试")

func parseSigningKeys(text string) []ed25519.PublicKey {
	var keys []ed25519.PublicKey
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(line)
		if err == nil && len(raw) == ed25519.PublicKeySize {
			keys = append(keys, ed25519.PublicKey(raw))
		}
	}
	return keys
}

func releaseSigningKeys() []ed25519.PublicKey { return parseSigningKeys(embeddedSigningKeys) }

func (a *app) trustedKeys() []ed25519.PublicKey {
	if a.signingKeys != nil {
		return a.signingKeys
	}
	return releaseSigningKeys()
}

// verifyReleaseSignature accepts a base64 detached signature made over the
// exact ZIP bytes with any of the trusted keys.
func verifyReleaseSignature(keys []ed25519.PublicKey, data []byte, sigText string) error {
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigText))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("签名文件格式不正确")
	}
	for _, key := range keys {
		if ed25519.Verify(key, data, sig) {
			return nil
		}
	}
	return errors.New("安装包签名无法通过可信公钥验证")
}

// parseRelease validates the GitHub release JSON. Everything the updater later
// relies on (download host and path, digest format, tag syntax) is checked here.
func parseRelease(body []byte) (release, error) {
	var data struct {
		Tag    string `json:"tag_name"`
		Body   string `json:"body"`
		Assets []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return release{}, err
	}
	if !releaseTagRe.MatchString(data.Tag) {
		return release{}, errors.New("Release 版本号无效")
	}
	rel := release{Version: strings.TrimPrefix(data.Tag, "v"), Notes: truncateUTF8(data.Body, 8000)}
	for _, asset := range data.Assets {
		switch asset.Name {
		case assetName:
			rel.URL, rel.Digest = asset.URL, asset.Digest
		case assetName + ".sig":
			rel.SigURL = asset.URL
		}
	}
	if rel.URL == "" {
		return release{}, errors.New("Release 缺少 Android ARM64 安装包")
	}
	for _, u := range []string{rel.URL, rel.SigURL} {
		if u == "" {
			continue
		}
		parsed, err := url.Parse(u)
		if err != nil || parsed.Scheme != "https" || parsed.Host != "github.com" || !strings.HasPrefix(parsed.Path, "/"+repo+"/releases/download/") {
			return release{}, errors.New("下载来源不合法")
		}
	}
	if len(rel.Digest) != 71 || !strings.HasPrefix(rel.Digest, "sha256:") {
		return release{}, errors.New("缺少安装包 SHA256 摘要")
	}
	if _, err := hex.DecodeString(strings.TrimPrefix(rel.Digest, "sha256:")); err != nil {
		return release{}, errors.New("SHA256 摘要格式不正确")
	}
	return rel, nil
}

// releaseCache remembers the latest release. The unauthenticated GitHub API
// allows 60 requests per hour per public IP, which a device behind carrier NAT
// may share with strangers, so repeated checks are answered from memory and
// refreshed with a conditional (ETag) request that does not count when unchanged.
type releaseCache struct {
	mu      sync.Mutex
	rel     release
	etag    string
	fetched time.Time
	have    bool
}

// latestRelease returns a release fetched no longer than maxAge ago. When
// GitHub cannot be reached and maxAge allows it, the previous answer is
// returned with stale=true.
func (a *app) latestRelease(ctx context.Context, maxAge time.Duration) (rel release, fetched time.Time, stale bool, err error) {
	c := &a.releases
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.have && time.Since(c.fetched) < maxAge {
		return c.rel, c.fetched, false, nil
	}
	apiURL := a.releaseAPI
	if apiURL == "" {
		apiURL = releaseAPIURL()
	}
	fresh, etag, notModified, err := fetchRelease(ctx, a.httpClient, apiURL, c.etag)
	if err != nil {
		if c.have && maxAge >= time.Minute {
			return c.rel, c.fetched, true, nil
		}
		return release{}, time.Time{}, false, err
	}
	if !notModified || !c.have {
		if notModified {
			// A 304 without a cached body cannot happen unless the ETag
			// was carried over; treat it as an error rather than guess.
			return release{}, time.Time{}, false, errors.New("GitHub 返回了无法使用的缓存响应")
		}
		c.rel, c.etag = fresh, etag
	}
	c.have, c.fetched = true, time.Now()
	return c.rel, c.fetched, false, nil
}

func releaseAPIURL() string { return "https://api.github.com/repos/" + repo + "/releases/latest" }

func fetchRelease(ctx context.Context, c *http.Client, apiURL, etag string) (rel release, newETag string, notModified bool, err error) {
	if c == nil {
		return release{}, "", false, errors.New("HTTPS 客户端未配置")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", apiURL, nil)
	if err != nil {
		return release{}, "", false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Android-Web-Desktop/"+version)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := c.Do(req)
	if err != nil {
		return release{}, "", false, explainNetworkError(err, resolvConfPath)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotModified:
		return release{}, etag, true, nil
	case resp.StatusCode == http.StatusTooManyRequests ||
		(resp.StatusCode == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0"):
		return release{}, "", false, errRateLimited
	case resp.StatusCode != http.StatusOK:
		return release{}, "", false, fmt.Errorf("GitHub HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return release{}, "", false, err
	}
	rel, err = parseRelease(body)
	return rel, resp.Header.Get("ETag"), false, err
}

// packageClient is the GitHub client without its overall 45-second request
// timeout: on a weak cellular link the package can take longer than that, and
// the caller's context already bounds the whole transfer.
func (a *app) packageClient() *http.Client {
	base := a.httpClient
	if base == nil {
		base = http.DefaultClient
	}
	c := *base
	c.Timeout = 0
	return &c
}

func (a *app) downloadAsset(ctx context.Context, assetURL string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", assetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Android-Web-Desktop/"+version)
	resp, err := a.packageClient().Do(req)
	if err != nil {
		return nil, explainNetworkError(err, resolvConfPath)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载失败 (HTTP %d)", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("下载内容超过大小限制")
	}
	return b, nil
}

// fetchVerifiedPackage downloads the release ZIP and checks its SHA-256 digest
// and, when signing keys are compiled in, its Ed25519 signature.
func (a *app) fetchVerifiedPackage(ctx context.Context, rel release) ([]byte, error) {
	b, err := a.downloadAsset(ctx, rel.URL, maxPackageSize)
	if err != nil {
		return nil, err
	}
	got := sha256.Sum256(b)
	want := strings.ToLower(strings.TrimPrefix(rel.Digest, "sha256:"))
	if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(got[:])), []byte(want)) != 1 {
		return nil, errors.New("SHA256 校验失败")
	}
	if keys := a.trustedKeys(); len(keys) > 0 {
		if rel.SigURL == "" {
			return nil, errors.New("该版本没有发布签名文件，已拒绝更新")
		}
		sig, err := a.downloadAsset(ctx, rel.SigURL, 1024)
		if err != nil {
			return nil, fmt.Errorf("无法获取签名文件：%w", err)
		}
		if err = verifyReleaseSignature(keys, b, string(sig)); err != nil {
			return nil, err
		}
	}
	return b, nil
}

// resolvConfPath is where the Go resolver of this static Linux binary looks for
// DNS servers. Ordinary Android builds have no such file; the service then
// only reaches a DNS server on the device itself (127.0.0.1:53 or [::1]:53),
// which hotspot devices such as the U30 Air run but phones and emulators
// usually do not.
const resolvConfPath = "/etc/resolv.conf"

// explainNetworkError turns a DNS lookup failure into an actionable message.
// Other errors are returned unchanged.
func explainNetworkError(err error, resolvConf string) error {
	var dnsErr *net.DNSError
	if !errors.As(err, &dnsErr) {
		return err
	}
	if _, statErr := os.Stat(resolvConf); os.IsNotExist(statErr) && !dnsErr.IsNotFound {
		return fmt.Errorf("设备上没有可用的 DNS 解析（缺少 %s，且本机 DNS 无响应），无法访问 %s；请检查设备联网，或改用 Windows 管理器更新、上传 APK：%w", resolvConf, dnsErr.Name, err)
	}
	return fmt.Errorf("无法解析域名 %s，请检查设备网络与 DNS：%w", dnsErr.Name, err)
}

func retryAfterSeconds(d time.Duration) string {
	if d < time.Second {
		d = time.Second
	}
	return strconv.Itoa(int((d + time.Second - 1) / time.Second))
}
