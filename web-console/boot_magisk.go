package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const magiskHook = "/data/adb/service.d/jiuliu-awd-boot.sh"
const magiskMarker = "boot-magisk.ready"
const magiskIntent = "boot-magisk.pending"
const magiskState = "/data/local/tmp/android-web-desktop"

// The shell code below is constant; no IP, package, or remote input is
// interpolated into a root command. The service always runs as Android shell.
const diagnosticShellGuard = `[ "$(/system/bin/id -u)" = 2000 ] && [ "$(/system/bin/id -g)" = 2000 ] && [ "$(/system/bin/id -Z)" = u:r:shell:s0 ] || { echo "UID/GID 或 SELinux 域检查失败" >&2; exit 71; }
eff= prm= inh= amb=0000000000000000
while read -r key value rest; do
 case "$key" in CapEff:) eff="$value";; CapPrm:) prm="$value";; CapInh:) inh="$value";; CapAmb:) amb="$value";; esac
done < /proc/self/status
[ "$eff:$prm:$inh:$amb" = 0000000000000000:0000000000000000:0000000000000000:0000000000000000 ] || { echo "Linux capabilities 未清除" >&2; exit 72; }
for group in $(/system/bin/id -G); do case "$group" in 2000|3003) ;; *) echo "附加组检查失败" >&2; exit 73;; esac; done
`

const shellGuard = `[ "$(/system/bin/id -u)" = 2000 ] && [ "$(/system/bin/id -g)" = 2000 ] && [ "$(/system/bin/id -Z)" = u:r:shell:s0 ] || exit 71
eff= prm= inh= amb=0000000000000000
while read -r key value rest; do
 case "$key" in CapEff:) eff="$value";; CapPrm:) prm="$value";; CapInh:) inh="$value";; CapAmb:) amb="$value";; esac
done < /proc/self/status
[ "$eff:$prm:$inh:$amb" = 0000000000000000:0000000000000000:0000000000000000:0000000000000000 ] || exit 72
for group in $(/system/bin/id -G); do case "$group" in 2000|3003) ;; *) exit 73;; esac; done
`

func verifyMagiskShellIdentity() error {
	if os.Getuid() != 2000 || os.Geteuid() != 2000 || os.Getgid() != 2000 || os.Getegid() != 2000 {
		return errors.New("Magisk 启动身份不是普通 ADB Shell")
	}
	b, e := os.ReadFile("/proc/self/attr/current")
	if e != nil || strings.Trim(string(b), "\x00\r\n") != "u:r:shell:s0" {
		return errors.New("Magisk SELinux 降权未验证")
	}
	b, e = os.ReadFile("/proc/self/status")
	if e != nil {
		return e
	}
	for _, name := range []string{"CapEff:", "CapPrm:", "CapInh:"} {
		found := false
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) == 2 && f[0] == name && f[1] == "0000000000000000" {
				found = true
			}
		}
		if !found {
			return errors.New("Magisk Linux capabilities 降权未验证")
		}
	}
	groups, e := os.Getgroups()
	if e != nil {
		return e
	}
	for _, g := range groups {
		if g != 2000 && g != 3003 {
			return errors.New("Magisk 启动附加组超出允许范围")
		}
	}
	return nil
}
func magiskBootConfigured(state string) bool {
	b, e := os.ReadFile(filepath.Join(state, magiskMarker))
	return e == nil && (string(b) == "v1\n" || string(b) == "v1-legacy\n")
}

// A recorded intent survives a crash between privileged hook creation and
// publishing readiness. Uninstall/downgrade must not silently abandon it.
func magiskLegacyHook(state string) bool {
	for _, name := range []string{magiskMarker, magiskIntent} {
		if b, e := os.ReadFile(filepath.Join(state, name)); e == nil && strings.TrimSpace(string(b)) == "v1-legacy" {
			return true
		}
	}
	return false
}
func magiskLegacyVersionSupported(v string) bool {
	p := strings.Split(v, ".")
	if len(p) != 3 {
		return false
	}
	a, e := strconv.Atoi(p[0])
	b, e2 := strconv.Atoi(p[1])
	c, e3 := strconv.Atoi(p[2])
	return e == nil && e2 == nil && e3 == nil && (a > 3 || a == 3 && (b > 0 || b == 0 && c >= 8))
}
func magiskBootTracked(state string) bool {
	for _, name := range []string{magiskMarker, magiskIntent} {
		if _, e := os.Lstat(filepath.Join(state, name)); !os.IsNotExist(e) {
			return true
		}
	}
	return false
}

// Shared system-only paths; never execute an untrusted PATH entry.
var androidSUPaths = []string{"/system/bin/su", "/system/xbin/su", "/sbin/su", "/debug_ramdisk/su", "/system_ext/bin/su", "/vendor/bin/su", "/odm/bin/su", "/product/bin/su", "/su/bin/su"}

func magiskSU() (string, error) { return magiskSUContext(context.Background()) }
func magiskSUContext(parent context.Context) (string, error) {
	for _, p := range androidSUPaths {
		ctx, cancel := context.WithTimeout(parent, 2*time.Second)
		b, e := exec.CommandContext(ctx, p, "-v").CombinedOutput()
		cancel()
		if e == nil && strings.Contains(strings.ToUpper(string(b)), "MAGISK") {
			return p, nil
		}
	}
	return "", errors.New("未识别到 MagiskSU（su -v）；其他 Root 实现暂不支持开机脚本，请检查 Shell 权限和 Magisk 版本")
}
func magiskRootCommand(su, command, input string) (string, error) {
	return magiskRootCommandContext(context.Background(), su, command, input)
}
func magiskRootCommandContext(parent context.Context, su, command, input string) (string, error) {
	return androidRootCommandContext(parent, su, "magisk", command, input)
}
func androidRootCommandContext(parent context.Context, su, style, command, input string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	args := []string{"-c", command}
	if style == "aosp" {
		args = []string{"0", "/system/bin/sh", "-c", command}
	}
	cmd := exec.CommandContext(ctx, su, args...)
	cmd.Stdin = strings.NewReader(input)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	b, e := cmd.CombinedOutput()
	if e != nil {
		return "", fmt.Errorf("Root 命令未完成：%s (%v)", strings.TrimSpace(string(b)), e)
	}
	return strings.TrimSpace(string(b)), nil
}
func magiskShellCommand(su, command string) string {
	// su path is selected exclusively from the constant list above.
	// The alternate legacy syntax omits -d only after privilege verification.
	return su + " -d -Z u:r:shell:s0 -g 2000 -G 3003 2000 -c '" + command + "'"
}
func magiskShellCommandVariant(su, command, variant string) string {
	cmd := magiskShellCommand(su, command)
	if variant == "v1-legacy" {
		cmd = strings.Replace(cmd, " -d ", " ", 1)
	}
	return cmd
}
func magiskHookContents(su string) string { return magiskHookVariant(su, "v1") }
func magiskHookVariant(su, variant string) string {
	return "#!/system/bin/sh\n# Android Web Desktop managed boot hook v1\nPATH=/system/bin\nexport PATH\n" +
		"i=0\nwhile [ \"$i\" -lt 12 ]; do\n" +
		"  " + magiskShellCommandVariant(su, shellGuard+"\n[ -x "+magiskState+"/current ] || exit 0\nexec "+magiskState+"/current -boot-action magisk-run", variant) + " && exit 0\n" +
		"  i=$((i+1))\n  /system/bin/sleep 5\ndone\nexit 1\n"
}

const magiskDirectoryGuard = `PATH=/system/bin
export PATH
[ "$(id -u)" = 0 ] || exit 80
for dir in /data/adb /data/adb/service.d; do
 [ -d "$dir" ] && [ ! -L "$dir" ] && [ "$(stat -c %u "$dir")" = 0 ] || exit 81
 case "$(stat -c %a "$dir")" in 700|750|755) ;; *) exit 82;; esac
done
`

func installMagiskHook(ctx context.Context, su, variant string) error {
	// Existing foreign files or symlinks are never overwritten. Compare a
	// previously installed hook byte-for-byte before reusing it.
	cmd := magiskDirectoryGuard + `
dst=/data/adb/service.d/jiuliu-awd-boot.sh
umask 077
tmp=$(mktemp /data/adb/service.d/.awd-boot-XXXXXXXX) || exit 83
trap 'rm -f "$tmp"' EXIT
cat > "$tmp" || exit 84
chmod 700 "$tmp" || exit 85
if [ -e "$dst" ] || [ -L "$dst" ]; then
 [ -f "$dst" ] && [ ! -L "$dst" ] && [ "$(stat -c %u "$dst")" = 0 ] && cmp -s "$tmp" "$dst" || exit 86
else
 mv "$tmp" "$dst" || exit 87
fi
[ "$(stat -c %a "$dst")" = 700 ] || exit 88
sync
printf 'AWD_HOOK_OK'
`
	out, e := magiskRootCommandContext(ctx, su, cmd, magiskHookVariant(su, variant))
	if e != nil {
		return e
	}
	if out != "AWD_HOOK_OK" {
		return errors.New("无法核实 Magisk 开机脚本")
	}
	return nil
}
func deleteMagiskHook(su, variant string) error {
	// Compare expected contents inside the protected directory before removal.
	cmd := magiskDirectoryGuard + `
dst=/data/adb/service.d/jiuliu-awd-boot.sh
[ -e "$dst" ] || { [ ! -L "$dst" ] && printf 'AWD_HOOK_REMOVED'; exit; }
[ -f "$dst" ] && [ ! -L "$dst" ] && [ "$(stat -c %u "$dst")" = 0 ] || exit 86
umask 077
tmp=$(mktemp /data/adb/service.d/.awd-boot-XXXXXXXX) || exit 83
trap 'rm -f "$tmp"' EXIT
cat > "$tmp" && cmp -s "$tmp" "$dst" || exit 86
rm "$dst" || exit 87
sync
printf 'AWD_HOOK_REMOVED'
`
	out, e := magiskRootCommand(su, cmd, magiskHookVariant(su, variant))
	if e != nil {
		return e
	}
	if out != "AWD_HOOK_REMOVED" {
		return errors.New("无法核实 Magisk 脚本已删除")
	}
	return nil
}
func enableMagiskBoot(state string) (bootStatus, error) {
	if state != magiskState {
		return bootStatus{}, errors.New("Magisk 自启仅支持标准设备安装目录")
	}
	old, e := readBootConfig(state)
	if e != nil {
		return bootStatus{}, e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	su, e := magiskSUContext(ctx)
	if e != nil {
		return bootStatus{}, e
	}
	// Execute only a fixed privilege check under the reduced identity, then
	// verify that this shell can read the actual installed service.
	identity, e := magiskRootCommandContext(ctx, su, "/system/bin/id -u", "")
	if e != nil {
		return bootStatus{}, fmt.Errorf("Shell 超级用户授权失败：%w", e)
	}
	if identity != "0" {
		return bootStatus{}, fmt.Errorf("Shell 未获得 UID 0：%s", identity)
	}
	variant := "v1"
	// Preserve the exact previously installed hook variant for upgrade/removal.
	if magiskBootTracked(state) {
		for _, name := range []string{magiskMarker, magiskIntent} {
			if b, e := os.ReadFile(filepath.Join(state, name)); e == nil && strings.TrimSpace(string(b)) == "v1-legacy" {
				variant = "v1-legacy"
			}
		}
	}
	probe := func(v string) (string, error) {
		return magiskRootCommandContext(ctx, su, magiskShellCommandVariant(su, diagnosticShellGuard+"\nexec "+magiskState+"/current -boot-action magisk-probe", v), "")
	}
	out, e := probe(variant)
	if (e != nil || out != `{"result":"shell-ok"}`) && variant == "v1" && !magiskBootTracked(state) && ctx.Err() == nil {
		// Older Magisk releases drop capabilities on a non-root UID without -d.
		// Both the shell and Go probe still require all relevant privileges absent.
		first := e
		variant = "v1-legacy"
		out, e = probe(variant)
		if e != nil {
			return bootStatus{}, fmt.Errorf("Magisk 降权检查失败（新版：%v；旧版：%w）", first, e)
		}
	}
	if e != nil {
		return bootStatus{}, fmt.Errorf("Magisk 降权启动检查失败：%w", e)
	}
	if out != `{"result":"shell-ok"}` {
		return bootStatus{}, fmt.Errorf("无法验证 Magisk 降权：%s", out)
	}
	if e = durableWrite(filepath.Join(state, magiskIntent), []byte(variant+"\n"), 0600); e != nil {
		return bootStatus{}, e
	}
	if e = installMagiskHook(ctx, su, variant); e != nil {
		return bootStatus{}, fmt.Errorf("Magisk 开机脚本配置失败：%w", e)
	}
	if e = durableWrite(filepath.Join(state, magiskMarker), []byte(variant+"\n"), 0600); e != nil {
		return bootStatus{}, e
	}
	if e = os.Remove(filepath.Join(state, magiskIntent)); e != nil && !os.IsNotExist(e) {
		return bootStatus{}, e
	}
	if e = syncDirectory(state); e != nil {
		return bootStatus{}, e
	}
	next := old
	next.Method = "magisk"
	next.Fallback = false
	next.RootReason = ""
	next.Enabled = false
	next.Pending = false
	if e = writeBootConfig(state, next); e != nil {
		return bootStatus{}, e
	}
	status, e := setBootConfig(state, true)
	if e != nil {
		if restore := writeBootConfig(state, old); restore != nil {
			return status, fmt.Errorf("%v; restore: %v", e, restore)
		}
	}
	return status, e
}
func removeMagiskBoot(state string) (bootStatus, error) {
	c, e := readBootConfig(state)
	if e != nil {
		return bootStatus{}, e
	}
	if !magiskBootTracked(state) {
		return getBootStatus(state)
	}
	if c.Method == "magisk" {
		if _, e = setBootConfig(state, false); e != nil {
			return bootStatus{}, e
		}
	}
	su, e := magiskSU()
	if e != nil {
		return bootStatus{}, e
	}
	variant := "v1"
	for _, name := range []string{magiskMarker, magiskIntent} {
		if b, e := os.ReadFile(filepath.Join(state, name)); e == nil && strings.TrimSpace(string(b)) == "v1-legacy" {
			variant = "v1-legacy"
		}
	}
	if e = deleteMagiskHook(su, variant); e != nil {
		return bootStatus{}, e
	}
	for _, name := range []string{magiskMarker, magiskIntent} {
		if e = os.Remove(filepath.Join(state, name)); e != nil && !os.IsNotExist(e) {
			return bootStatus{}, e
		}
	}
	if e = syncDirectory(state); e != nil {
		return bootStatus{}, e
	}
	if c.Method == "magisk" {
		c.Method = "adb"
		c.Enabled = false
		c.Pending = false
		if e = writeBootConfig(state, c); e != nil {
			return bootStatus{}, e
		}
	}
	return getBootStatus(state)
}

func bootMagiskVersionSupported(v string) bool {
	p := strings.Split(v, ".")
	if len(p) != 3 {
		return false
	}
	a, e := strconv.Atoi(p[0])
	b, e2 := strconv.Atoi(p[1])
	c, e3 := strconv.Atoi(p[2])
	return e == nil && e2 == nil && e3 == nil && (a > 3 || a == 3 && (b > 0 || b == 0 && c >= 6))
}
