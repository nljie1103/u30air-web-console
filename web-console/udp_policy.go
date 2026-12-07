package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const udpTag = "awd-udp-v1"
const udpFile = "udp-policy.json"

type udpTarget struct {
	MAC       string `json:"mac"`
	Interface string `json:"interface"`
	Note      string `json:"note,omitempty"`
}
type udpConfig struct {
	Targets []udpTarget `json:"targets"`
}
type udpPeer struct {
	IP        string `json:"ip"`
	MAC       string `json:"mac"`
	Interface string `json:"interface"`
}
type udpStatus struct {
	RootAvailable bool              `json:"root_available"`
	RootEnabled   bool              `json:"root_enabled"`
	Supported     bool              `json:"supported"`
	Reason        string            `json:"reason"`
	Offload       string            `json:"offload"`
	Targets       []udpTarget       `json:"targets"`
	Peers         []udpPeer         `json:"peers"`
	Installed     bool              `json:"installed"`
	Counts        map[string]uint64 `json:"counts"`
	Interface     string            `json:"interface"`
}
type udpRequest struct {
	Action string `json:"action"`
	MAC    string `json:"mac"`
	Note   string `json:"note"`
}

var udpIfaceRE = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_.-]{0,14}$")

func canonicalMAC(s string) (string, error) {
	h, e := net.ParseMAC(s)
	if e != nil || len(h) != 6 || h[0]&1 != 0 || strings.EqualFold(h.String(), "00:00:00:00:00:00") {
		return "", errors.New("请输入有效单播 MAC 地址")
	}
	return strings.ToUpper(h.String()), nil
}
func readUDPConfig(state string) (udpConfig, error) {
	var c udpConfig
	b, e := os.ReadFile(filepath.Join(state, udpFile))
	if os.IsNotExist(e) {
		return udpConfig{Targets: []udpTarget{}}, nil
	}
	if e != nil {
		return c, e
	}
	if len(b) > 32768 {
		return c, errors.New("UDP 配置过长")
	}
	if e = json.Unmarshal(b, &c); e != nil {
		return c, e
	}
	if c.Targets == nil || len(c.Targets) > 32 {
		return c, errors.New("UDP 配置无效")
	}
	seen := map[string]bool{}
	for _, t := range c.Targets {
		mac, e := canonicalMAC(t.MAC)
		if e != nil || mac != t.MAC || !udpIfaceRE.MatchString(t.Interface) || len(t.Note) > 160 || seen[t.MAC] {
			return c, errors.New("UDP 配置无效")
		}
		seen[t.MAC] = true
	}
	return c, nil
}
func writeUDPConfig(state string, c udpConfig) error {
	b, e := json.Marshal(c)
	if e != nil {
		return e
	}
	return durableWrite(filepath.Join(state, udpFile), b, 0600)
}

// Device commands use fixed binaries and argv; never execute a shell or
// elevate privileges automatically. Only existing CAP_NET_ADMIN is accepted.
type udpRunner func(string, ...string) (string, error)

func androidUDPCommand(name string, args ...string) (string, error) {
	switch name {
	case "iptables", "ip6tables", "ip", "settings", "dumpsys":
	default:
		return "", errors.New("unsupported command")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	out, e := exec.CommandContext(ctx, "/system/bin/"+name, args...).CombinedOutput()
	if len(out) > 1<<20 {
		return "", errors.New("防火墙输出过长")
	}
	if e != nil {
		return "", fmt.Errorf("%s: %s (%v)", name, strings.TrimSpace(string(out)), e)
	}
	return string(out), nil
}

// Root is optional and must be explicitly authorized by the owner from ADB.
// No generic root RPC is exposed. Every root invocation is a fixed firewall
// binary with a bounded argv; the platform su implementation controls consent.
func udpSU() string {
	for _, p := range androidSUPaths {
		if i, e := os.Stat(p); e == nil && i.Mode().IsRegular() && i.Mode().Perm()&0111 != 0 {
			return p
		}
	}
	return ""
}

var udpArgRE = regexp.MustCompile("^[A-Za-z0-9_.:-]{1,64}$")

func rootUDPCommand(name string, args ...string) (string, error) {
	if name != "iptables" && name != "ip6tables" {
		return androidUDPCommand(name, args...)
	}
	su := udpSU()
	if su == "" {
		return "", errors.New("未发现 su；请检查设备 Root 与 Shell 授权")
	}
	return rootUDPCommandVia(su, "magisk", name, args...)
}
func rootUDPCommandVia(su, style, name string, args ...string) (string, error) {
	if name != "iptables" && name != "ip6tables" {
		return androidUDPCommand(name, args...)
	}
	for _, arg := range args {
		if !udpArgRE.MatchString(arg) {
			return "", errors.New("invalid firewall argument")
		}
	}
	// Never try another privileged command after a write might have occurred.
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	return androidRootCommandContext(ctx, su, style, "/system/bin/"+name+" "+strings.Join(args, " "), "")
}
func udpRootEnabled(state string) bool {
	b, e := os.ReadFile(filepath.Join(state, "udp-root.enabled"))
	return e == nil && strings.TrimSpace(string(b)) == "1"
}
func udpRunnerFor(state string) udpRunner {
	if !udpRootEnabled(state) {
		return androidUDPCommand
	}
	b, _ := os.ReadFile(filepath.Join(state, "udp-root.path"))
	parts := strings.Fields(string(b))
	su, style := "", "magisk"
	if len(parts) > 0 {
		su = parts[0]
	}
	if len(parts) == 2 && parts[1] == "aosp" {
		style = "aosp"
	}
	for _, p := range androidSUPaths {
		if su == p {
			return func(name string, args ...string) (string, error) { return rootUDPCommandVia(p, style, name, args...) }
		}
	}
	return rootUDPCommand
}
func authorizeUDPRoot(state string) error {
	paths := []string{}
	for _, p := range androidSUPaths {
		if i, e := os.Stat(p); e == nil && i.Mode().IsRegular() && i.Mode().Perm()&0111 != 0 {
			paths = append(paths, p)
		}
	}
	return authorizeUDPRootWith(state, paths, androidRootCommandContext)
}

type rootProbe func(context.Context, string, string, string, string) (string, error)

func authorizeUDPRootWith(state string, paths []string, command rootProbe) error {
	cfg, e := readUDPConfig(state)
	if e != nil {
		return e
	}
	if len(cfg.Targets) > 0 {
		return errors.New("请先清除原有规则，再切换防火墙权限方式")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()
	var reasons []string
	for _, su := range paths {
		if ctx.Err() != nil {
			break
		}
		style := "magisk"
		uid, e := command(ctx, su, style, "/system/bin/id -u", "")
		// AOSP su uses a numeric UID and an explicit executable instead of -c.
		// Try the alternate syntax only on option/argument errors, not a denial.
		if e != nil {
			msg := strings.ToLower(e.Error())
			if strings.Contains(msg, "invalid uid") || strings.Contains(msg, "unknown option") || strings.Contains(msg, "invalid option") || strings.Contains(msg, "unrecognized option") {
				style = "aosp"
				uid, e = command(ctx, su, style, "/system/bin/id -u", "")
			}
		}
		if e != nil || uid != "0" {
			reasons = append(reasons, fmt.Sprintf("%s：Shell 未获得 UID 0 (%v, %s)", su, e, uid))
			continue
		}
		run := func(name string, args ...string) (string, error) {
			return command(ctx, su, style, "/system/bin/"+name+" "+strings.Join(args, " "), "")
		}
		ok := true
		for _, family := range []string{"iptables", "ip6tables"} {
			if _, _, e := udpRules(run, family); e != nil {
				reasons = append(reasons, fmt.Sprintf("%s：已获得 Root，但 %s 不可读：%v", su, family, e))
				ok = false
				break
			}
		}
		if ok {
			if e := durableWrite(filepath.Join(state, "udp-root.path"), []byte(su+" "+style+"\n"), 0600); e != nil {
				return e
			}
			return durableWrite(filepath.Join(state, "udp-root.enabled"), []byte("1\n"), 0600)
		}
	}
	if len(reasons) == 0 {
		return errors.New("未发现可执行的 su；请检查设备实际 Root 与 Shell 权限")
	}
	return errors.New(strings.Join(reasons, "；"))
}
func revokeUDPRoot(state string) error {
	// Clear managed rules first. Do not abandon rules that still need root.
	if _, e := changeUDP(state, "", udpRequest{Action: "clear"}, udpRunnerFor(state)); e != nil {
		return e
	}
	if e := os.Remove(filepath.Join(state, "udp-root.enabled")); e != nil && !os.IsNotExist(e) {
		return e
	}
	if e := os.Remove(filepath.Join(state, "udp-root.path")); e != nil && !os.IsNotExist(e) {
		return e
	}
	return syncDirectory(state)
}

func udpInterface(addr string) string {
	host, _, e := net.SplitHostPort(addr)
	if e != nil {
		return ""
	}
	ifaces, e := net.Interfaces()
	if e != nil {
		return ""
	}
	for _, i := range ifaces {
		if !udpIfaceRE.MatchString(i.Name) || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		bad := false
		for _, p := range []string{"rmnet", "ccmni", "pdp", "wwan", "tun", "tap", "ppp", "ipsec", "vti"} {
			if strings.HasPrefix(strings.ToLower(i.Name), p) {
				bad = true
			}
		}
		if bad {
			continue
		}
		as, e := i.Addrs()
		if e != nil {
			continue
		}
		for _, a := range as {
			ip, _, e := net.ParseCIDR(a.String())
			if e == nil && ip.String() == host {
				return i.Name
			}
		}
	}
	return ""
}
func udpPeers(run udpRunner, iface string) []udpPeer {
	peers := []udpPeer{}
	if iface == "" {
		return peers
	}
	out, e := run("ip", "neigh", "show", "dev", iface)
	if e != nil {
		return peers
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || net.ParseIP(f[0]) == nil {
			continue
		}
		for i := 1; i+1 < len(f); i++ {
			if f[i] != "lladdr" {
				continue
			}
			mac, e := canonicalMAC(f[i+1])
			if e != nil || seen[mac] {
				break
			}
			seen[mac] = true
			peers = append(peers, udpPeer{f[0], mac, iface})
			break
		}
		if len(peers) >= 64 {
			break
		}
	}
	return peers
}
func udpRule(t udpTarget) []string {
	return []string{"-i", t.Interface, "-p", "udp", "-m", "mac", "--mac-source", t.MAC, "-m", "comment", "--comment", udpTag, "-j", "DROP"}
}
func udpCall(run udpRunner, family string, args ...string) (string, error) {
	return run(family, append([]string{"-w", "2"}, args...)...)
}

// Only exact project-owned rules are recognized. Foreign rules are never
// deleted, flushed, or replaced. Unknown rules carrying our tag fail closed.
func udpRules(run udpRunner, family string) ([]udpTarget, bool, error) {
	out, e := udpCall(run, family, "-S", "FORWARD")
	if e != nil {
		return nil, false, e
	}
	targets := []udpTarget{}
	leading := true
	ordered := true
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "-A" || fields[1] != "FORWARD" {
			continue
		}
		tagged := false
		for i := 2; i+1 < len(fields); i++ {
			if fields[i] == "--comment" && strings.Trim(fields[i+1], "\"") == udpTag {
				tagged = true
			}
		}
		if !tagged {
			leading = false
			continue
		}
		if !leading {
			ordered = false
		}
		if len(fields) != 16 || fields[2] != "-i" || fields[4] != "-p" || fields[5] != "udp" || !udpIfaceRE.MatchString(fields[3]) {
			return nil, false, errors.New("发现无法识别的本项目防火墙规则")
		}
		mac, e := canonicalMAC(fields[9])
		if e != nil {
			return nil, false, e
		}
		t := udpTarget{MAC: mac, Interface: fields[3]}
		fields[9] = mac
		fields[13] = strings.Trim(fields[13], "\"")
		if strings.Join(fields[2:], " ") != strings.Join(udpRule(t), " ") {
			return nil, false, errors.New("本项目规则格式不匹配")
		}
		targets = append(targets, t)
		if len(targets) > 64 {
			return nil, false, errors.New("本项目规则数量异常")
		}
	}
	return targets, ordered, nil
}

// -C is read-only. Accept an exact "rule absent" result, not an
// unsupported extension or arbitrary failure. Successful reads alone do
// not prove that the kernel supports the MAC match.
func udpProbe(run udpRunner, family, iface string) error {
	if !udpIfaceRE.MatchString(iface) {
		return errors.New("局域网接口无效")
	}
	t := udpTarget{MAC: "02:00:00:00:00:01", Interface: iface}
	out, e := udpCall(run, family, append([]string{"-C", "FORWARD"}, udpRule(t)...)...)
	if e == nil {
		msg := strings.ToLower(out)
		if strings.Contains(msg, "warning") || strings.Contains(msg, "not supported") || strings.Contains(msg, "missing kernel") {
			return errors.New("MAC 匹配能力检查返回内核警告")
		}
		return nil
	}
	msg := strings.ToLower(e.Error())
	if strings.Contains(msg, "bad rule (does a matching rule exist in that chain?)") && !strings.Contains(msg, "warning") && !strings.Contains(msg, "not supported") && !strings.Contains(msg, "missing kernel") {
		return nil
	}
	return fmt.Errorf("%s MAC 匹配能力无法确认：%w", family, e)
}
func udpVersionSupported(v string) bool {
	p := strings.Split(v, ".")
	if len(p) != 3 {
		return false
	}
	a, e := strconv.Atoi(p[0])
	b, e2 := strconv.Atoi(p[1])
	c, e3 := strconv.Atoi(p[2])
	return e == nil && e2 == nil && e3 == nil && (a > 3 || a == 3 && (b > 0 || b == 0 && c >= 4))
}
func udpSame(a, b []udpTarget) bool {
	if len(a) != len(b) {
		return false
	}
	keys := func(ts []udpTarget) []string {
		out := []string{}
		for _, t := range ts {
			out = append(out, t.Interface+"/"+t.MAC)
		}
		sort.Strings(out)
		return out
	}
	return strings.Join(keys(a), ",") == strings.Join(keys(b), ",")
}
func udpCounts(run udpRunner, family string, counts map[string]uint64) {
	out, e := udpCall(run, family, "-L", "FORWARD", "-n", "-v", "-x")
	if e != nil {
		return
	}
	for _, line := range strings.Split(out, "\n") {
		if !strings.Contains(line, "/* "+udpTag+" */") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		n, e := strconv.ParseUint(f[0], 10, 64)
		if e != nil {
			continue
		}
		for _, v := range f {
			if mac, e := canonicalMAC(v); e == nil {
				counts[family+"/"+mac] += n
				break
			}
		}
	}
}
func getUDPStatus(state, addr string, run udpRunner) (udpStatus, error) {
	cfg, e := readUDPConfig(state)
	if e != nil {
		return udpStatus{}, e
	}
	s := udpStatus{Targets: cfg.Targets, Counts: map[string]uint64{}, Interface: udpInterface(addr), Offload: "未知：需实际客户端测试，硬件或 eBPF 转发可能绕过规则"}
	s.RootAvailable = udpSU() != ""
	s.RootEnabled = udpRootEnabled(state)
	s.Peers = udpPeers(run, s.Interface)
	s.Installed = true
	for _, family := range []string{"iptables", "ip6tables"} {
		rules, ordered, e := udpRules(run, family)
		if e != nil {
			s.Installed = false
			s.Reason = "无法读取 " + family + "；需要已有防火墙权限：" + e.Error()
			return s, nil
		}
		if !ordered || !udpSame(rules, cfg.Targets) {
			s.Installed = false
		}
		udpCounts(run, family, s.Counts)
	}
	for _, t := range cfg.Targets {
		if t.Interface != s.Interface {
			s.Installed = false
		}
	}
	s.Supported = s.Interface != ""
	if s.Supported {
		for _, f := range []string{"iptables", "ip6tables"} {
			if e := udpProbe(run, f, s.Interface); e != nil {
				s.Supported = false
				s.Reason = e.Error()
				return s, nil
			}
		}
	}
	if !s.Supported {
		s.Reason = "无法确认网页服务所在局域网接口"
	} else if !s.Installed {
		s.Reason = "配置与内核规则不一致，请重新应用或清除"
	} else {
		s.Reason = "IPv4/IPv6 MAC 匹配检查通过；写入及实际转发仍需验证"
	}
	if val, e := run("settings", "get", "global", "tether_offload_disabled"); e == nil && strings.TrimSpace(val) == "1" {
		s.Offload = "系统设置请求关闭硬件卸载；eBPF/厂商加速仍需验证"
	}
	return s, nil
}

// Reconcile only our rules. Insert missing rules before other FORWARD rules,
// then remove obsolete ones. No broad ACCEPT or default-policy change.
func reconcileUDP(run udpRunner, family string, want []udpTarget) error {
	old, ordered, e := udpRules(run, family)
	if e != nil {
		return e
	}
	if ordered && udpSame(old, want) {
		return nil
	}
	key := func(t udpTarget) string { return t.Interface + "/" + t.MAC }
	needed := map[string]bool{}
	for _, t := range want {
		needed[key(t)] = true
	}
	existing := map[string]int{}
	for _, t := range old {
		existing[key(t)]++
	}
	if ordered {
		for i := len(want) - 1; i >= 0; i-- {
			t := want[i]
			if existing[key(t)] == 0 {
				if _, e = udpCall(run, family, append([]string{"-I", "FORWARD", "1"}, udpRule(t)...)...); e != nil {
					return e
				}
			}
		}
		for _, t := range old {
			k := key(t)
			if !needed[k] || existing[k] > 1 {
				if _, e = udpCall(run, family, append([]string{"-D", "FORWARD"}, udpRule(t)...)...); e != nil {
					return e
				}
				existing[k]--
			}
		}
	} else {
		// A vendor chain was inserted ahead of ours. Explicit repair replaces
		// only owned rules; never change or reorder the vendor rules themselves.
		for _, t := range old {
			if _, e = udpCall(run, family, append([]string{"-D", "FORWARD"}, udpRule(t)...)...); e != nil {
				return e
			}
		}
		for i := len(want) - 1; i >= 0; i-- {
			if _, e = udpCall(run, family, append([]string{"-I", "FORWARD", "1"}, udpRule(want[i])...)...); e != nil {
				return e
			}
		}
	}
	got, ordered, e := udpRules(run, family)
	if e != nil {
		return e
	}
	if !ordered || !udpSame(got, want) {
		return errors.New("内核规则校验失败")
	}
	return nil
}

// Caller holds maintenance lock. Persist desired state before kernel writes;
// a crash leaves a visible discrepancy instead of a false success.
func changeUDP(state, addr string, req udpRequest, run udpRunner) (udpStatus, error) {
	_, statErr := os.Stat(filepath.Join(state, udpFile))
	if statErr != nil && !os.IsNotExist(statErr) {
		return udpStatus{}, statErr
	}
	old, e := readUDPConfig(state)
	if e != nil {
		return udpStatus{}, e
	}
	next := udpConfig{Targets: append([]udpTarget{}, old.Targets...)}
	switch req.Action {
	case "add":
		mac, e := canonicalMAC(req.MAC)
		if e != nil {
			return udpStatus{}, e
		}
		iface := udpInterface(addr)
		if iface == "" {
			return udpStatus{}, errors.New("局域网接口未确认")
		}
		if len(req.Note) > 160 {
			return udpStatus{}, errors.New("备注过长")
		}
		found := false
		for i, t := range next.Targets {
			if t.MAC == mac {
				next.Targets[i] = udpTarget{mac, iface, req.Note}
				found = true
			}
		}
		if !found {
			if len(next.Targets) >= 32 {
				return udpStatus{}, errors.New("最多 32 个客户端")
			}
			next.Targets = append(next.Targets, udpTarget{mac, iface, req.Note})
		}
	case "remove":
		mac, e := canonicalMAC(req.MAC)
		if e != nil {
			return udpStatus{}, e
		}
		next.Targets = []udpTarget{}
		for _, t := range old.Targets {
			if t.MAC != mac {
				next.Targets = append(next.Targets, t)
			}
		}
	case "clear":
		next.Targets = []udpTarget{}
	case "apply":
		iface := udpInterface(addr)
		if iface == "" && len(next.Targets) > 0 {
			return udpStatus{}, errors.New("局域网接口未确认")
		}
		for _, t := range next.Targets {
			if t.Interface != iface {
				return udpStatus{}, errors.New("局域网接口已变化，请删除后重新添加规则")
			}
		}
	default:
		return udpStatus{}, errors.New("未知 UDP 操作")
	}
	if req.Action == "add" || req.Action == "apply" {
		if len(next.Targets) > 0 {
			iface := udpInterface(addr)
			for _, t := range next.Targets {
				if t.Interface != iface {
					return udpStatus{}, errors.New("已有规则的局域网接口已变化，请先解除旧规则")
				}
			}
			for _, f := range []string{"iptables", "ip6tables"} {
				if e = udpProbe(run, f, iface); e != nil {
					return udpStatus{}, e
				}
			}
		}
	}
	// Capture both actual families before any writes, including orphan rules.
	snapshots := map[string][]udpTarget{}
	for _, f := range []string{"iptables", "ip6tables"} {
		r, _, e := udpRules(run, f)
		if e != nil {
			return udpStatus{}, e
		}
		snapshots[f] = r
	}
	if e = writeUDPConfig(state, next); e != nil {
		return udpStatus{}, e
	}
	for _, f := range []string{"iptables", "ip6tables"} {
		if e = reconcileUDP(run, f, next.Targets); e != nil {
			failures := []string{}
			for _, family := range []string{"iptables", "ip6tables"} {
				if err := reconcileUDP(run, family, snapshots[family]); err != nil {
					failures = append(failures, err.Error())
				}
			}
			if len(failures) == 0 && os.IsNotExist(statErr) {
				if err := os.Remove(filepath.Join(state, udpFile)); err != nil && !os.IsNotExist(err) {
					failures = append(failures, err.Error())
				}
				if err := syncDirectory(state); err != nil {
					failures = append(failures, err.Error())
				}
			} else if err := writeUDPConfig(state, old); err != nil {
				failures = append(failures, err.Error())
			}
			if len(failures) > 0 {
				return udpStatus{}, fmt.Errorf("规则修改失败且恢复不完整，请检查状态：%v；%s", e, strings.Join(failures, "; "))
			}
			return udpStatus{}, fmt.Errorf("规则修改失败，已恢复此前规则：%w", e)
		}
	}
	status, e := getUDPStatus(state, addr, run)
	if e != nil {
		return status, e
	}
	// Only erase the intent file after both families are confirmed empty.
	if len(next.Targets) == 0 && status.Installed {
		if e = os.Remove(filepath.Join(state, udpFile)); e != nil && !os.IsNotExist(e) {
			return status, e
		}
		if e = syncDirectory(state); e != nil {
			return status, e
		}
	}
	return status, nil
}
func restoreUDPAfterReady(state, addr string) error {
	if _, e := os.Stat(filepath.Join(state, udpFile)); os.IsNotExist(e) {
		return nil
	} else if e != nil {
		return e
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		lock, e := acquireWriteMaintenance(state)
		if e != nil {
			time.Sleep(time.Second)
			continue
		}
		defer lock.Close()
		_, id, current, e := currentInstallation(state)
		if e != nil || id.PID != os.Getpid() || current != addr {
			return errors.New("UDP 恢复时服务实例已变化")
		}
		return restoreUDPOnStart(state, addr)
	}
	return errors.New("设备维护未结束，请手动重新应用 UDP 规则")
}
func restoreUDPOnStart(state, addr string) error {
	cfg, e := readUDPConfig(state)
	if e != nil {
		return e
	}
	if len(cfg.Targets) == 0 {
		if _, e = os.Stat(filepath.Join(state, udpFile)); os.IsNotExist(e) {
			return nil
		} else if e != nil {
			return e
		}
	}
	_, e = changeUDP(state, addr, udpRequest{Action: "apply"}, udpRunnerFor(state))
	return e
}
func cleanupUDPOnUninstall(state string) error {
	cfg, e := readUDPConfig(state)
	if e != nil {
		return e
	}
	if _, e = os.Stat(filepath.Join(state, udpFile)); os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	// Even an empty config may coexist with stale rules after interruption.
	_ = cfg
	_, e = changeUDP(state, "", udpRequest{Action: "clear"}, udpRunnerFor(state))
	return e
}

func runUDPAction(state, action, mac, note string) (udpStatus, error) {
	lock, e := acquireWriteMaintenance(state)
	if e != nil {
		return udpStatus{}, e
	}
	defer lock.Close()
	_, _, addr, e := currentInstallation(state)
	if e != nil {
		return udpStatus{}, e
	}
	switch action {
	case "root-enable":
		if e = authorizeUDPRoot(state); e != nil {
			return udpStatus{}, e
		}
	case "root-disable":
		if e = revokeUDPRoot(state); e != nil {
			return udpStatus{}, e
		}
	case "status":
	default:
		return changeUDP(state, addr, udpRequest{Action: action, MAC: mac, Note: note}, udpRunnerFor(state))
	}
	return getUDPStatus(state, addr, udpRunnerFor(state))
}
