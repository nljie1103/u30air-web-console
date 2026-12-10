package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type fakeUDP struct {
	rules       map[string][]string
	mutations   int
	deny        string
	fail        string
	unsupported bool
}

func newFakeUDP() *fakeUDP {
	return &fakeUDP{rules: map[string][]string{"iptables": {"-A FORWARD -j ACCEPT"}, "ip6tables": {"-A FORWARD -j ACCEPT"}}}
}
func (f *fakeUDP) run(name string, args ...string) (string, error) {
	switch name {
	case "ip":
		return "192.168.0.2 lladdr 02:11:22:33:44:55 REACHABLE\n", nil
	case "settings":
		return "0", nil
	}
	if name == f.deny {
		return "", errors.New("Permission denied")
	}
	if len(args) < 4 || args[0] != "-w" || args[1] != "2" || args[3] != "FORWARD" {
		return "", fmt.Errorf("unexpected argv %v", args)
	}
	switch args[2] {
	case "-S":
		return "-P FORWARD ACCEPT\n" + strings.Join(f.rules[name], "\n"), nil
	case "-C":
		if f.unsupported {
			return "", errors.New("Warning: Extension mac revision 0 not supported, missing kernel module? Bad rule (does a matching rule exist in that chain?)")
		}
		return "", errors.New("Bad rule (does a matching rule exist in that chain?)")
	case "-L":
		return "12 123 DROP udp -- br0 * 0.0.0.0/0 0.0.0.0/0 MAC 02:11:22:33:44:55 /* awd-udp-v1 */\n", nil
	case "-I":
		f.mutations++
		if name == f.fail {
			f.fail = ""
			return "", errors.New("injected insertion failure")
		}
		if args[4] != "1" {
			return "", errors.New("not first")
		}
		f.rules[name] = append([]string{"-A FORWARD " + strings.Join(args[5:], " ")}, f.rules[name]...)
		return "", nil
	case "-D":
		f.mutations++
		line := "-A FORWARD " + strings.Join(args[4:], " ")
		for i, r := range f.rules[name] {
			if line == r {
				f.rules[name] = append(f.rules[name][:i], f.rules[name][i+1:]...)
				return "", nil
			}
		}
		return "", errors.New("rule not found")
	}
	return "", errors.New("unexpected firewall command")
}
func testUDPAddress(t *testing.T) string {
	t.Helper()
	ifaces, e := net.Interfaces()
	if e != nil {
		t.Fatal(e)
	}
	for _, i := range ifaces {
		as, _ := i.Addrs()
		for _, a := range as {
			ip, _, e := net.ParseCIDR(a.String())
			if e == nil && ip.To4() != nil && ip.IsPrivate() {
				addr := ip.String() + ":8765"
				if udpInterface(addr) != "" {
					return addr
				}
			}
		}
	}
	t.Skip("no eligible private interface")
	return ""
}
func TestUDPPolicyMACValidation(t *testing.T) {
	for _, s := range []string{"00:00:00:00:00:00", "ff:ff:ff:ff:ff:ff", "01:11:22:33:44:55", "02:11:22:33:44:55;id", "02:11:22:33:44:55:66:77"} {
		if _, e := canonicalMAC(s); e == nil {
			t.Fatal(s)
		}
	}
	if mac, e := canonicalMAC("02:ab:cd:ef:12:34"); e != nil || mac != "02:AB:CD:EF:12:34" {
		t.Fatal(mac, e)
	}
}
func TestUDPPolicyScopedAndIdempotent(t *testing.T) {
	state, addr := t.TempDir(), testUDPAddress(t)
	f := newFakeUDP()
	a := udpRequest{Action: "add", MAC: "02:11:22:33:44:55", Note: "iPhone"}
	status, e := changeUDP(state, addr, a, f.run)
	if e != nil || !status.Installed || !status.Supported || len(status.Targets) != 1 {
		t.Fatal(status, e)
	}
	if status.Counts["iptables/02:11:22:33:44:55"] != 12 {
		t.Fatal(status.Counts)
	}
	for _, family := range []string{"iptables", "ip6tables"} {
		rules := f.rules[family]
		if len(rules) != 2 || rules[1] != "-A FORWARD -j ACCEPT" || !strings.Contains(rules[0], "-i "+udpInterface(addr)+" -p udp -m mac --mac-source 02:11:22:33:44:55") || !strings.HasSuffix(rules[0], "-j DROP") {
			t.Fatal(rules)
		}
	}
	before := f.mutations
	if _, e = changeUDP(state, addr, a, f.run); e != nil || f.mutations != before {
		t.Fatal("not idempotent", e)
	}
	b := udpRequest{Action: "add", MAC: "02:11:22:33:44:66"}
	if _, e = changeUDP(state, addr, b, f.run); e != nil || f.mutations != before+2 {
		t.Fatal("existing rules disturbed", e)
	}
	if _, e = changeUDP(state, addr, udpRequest{Action: "remove", MAC: a.MAC}, f.run); e != nil {
		t.Fatal(e)
	}
	if len(f.rules["iptables"]) != 2 || !strings.Contains(f.rules["iptables"][0], b.MAC) {
		t.Fatal(f.rules)
	}
	if _, e = changeUDP(state, addr, udpRequest{Action: "clear"}, f.run); e != nil {
		t.Fatal(e)
	}
	for _, r := range f.rules {
		if len(r) != 1 || r[0] != "-A FORWARD -j ACCEPT" {
			t.Fatal(r)
		}
	}
	if _, e = os.Stat(filepath.Join(state, udpFile)); !os.IsNotExist(e) {
		t.Fatal("empty intent retained", e)
	}
}
func TestUDPPolicyRollbackIPv6Failure(t *testing.T) {
	state, addr := t.TempDir(), testUDPAddress(t)
	f := newFakeUDP()
	f.fail = "ip6tables"
	_, e := changeUDP(state, addr, udpRequest{Action: "add", MAC: "02:11:22:33:44:55"}, f.run)
	if e == nil || !strings.Contains(e.Error(), "已恢复") {
		t.Fatal(e)
	}
	for _, r := range f.rules {
		if len(r) != 1 || r[0] != "-A FORWARD -j ACCEPT" {
			t.Fatal(r)
		}
	}
	c, e := readUDPConfig(state)
	if e != nil || len(c.Targets) != 0 {
		t.Fatal(c, e)
	}
}
func TestUDPPolicyPermissionAndMissingModule(t *testing.T) {
	state, addr := t.TempDir(), testUDPAddress(t)
	for _, mode := range []string{"permission", "module"} {
		t.Run(mode, func(t *testing.T) {
			f := newFakeUDP()
			if mode == "permission" {
				f.deny = "ip6tables"
			} else {
				f.unsupported = true
			}
			s, e := getUDPStatus(state, addr, f.run)
			if e != nil || s.Supported {
				t.Fatal(s, e)
			}
			if _, e = changeUDP(state, addr, udpRequest{Action: "add", MAC: "02:11:22:33:44:55"}, f.run); e == nil || f.mutations != 0 {
				t.Fatal("unsafe mutation", e)
			}
			if _, e = os.Stat(filepath.Join(state, udpFile)); !os.IsNotExist(e) {
				t.Fatal(e)
			}
		})
	}
}
func TestUDPPolicyForeignAndDrift(t *testing.T) {
	state, addr := t.TempDir(), testUDPAddress(t)
	f := newFakeUDP()
	t1 := udpTarget{MAC: "02:11:22:33:44:55", Interface: udpInterface(addr)}
	if e := writeUDPConfig(state, udpConfig{Targets: []udpTarget{t1}}); e != nil {
		t.Fatal(e)
	}
	s, e := getUDPStatus(state, addr, f.run)
	if e != nil || s.Installed {
		t.Fatal(s, e)
	}
	if _, e = changeUDP(state, addr, udpRequest{Action: "apply"}, f.run); e != nil {
		t.Fatal(e)
	}
	f.rules["iptables"] = append([]string{"-A FORWARD -j RETURN"}, f.rules["iptables"]...)
	s, e = getUDPStatus(state, addr, f.run)
	if e != nil || s.Installed {
		t.Fatal(s, e)
	}
	if _, e = changeUDP(state, addr, udpRequest{Action: "apply"}, f.run); e != nil {
		t.Fatal(e)
	}
	if f.rules["iptables"][1] != "-A FORWARD -j RETURN" || f.rules["iptables"][2] != "-A FORWARD -j ACCEPT" {
		t.Fatal(f.rules)
	}
	f.rules["iptables"] = append(f.rules["iptables"], "-A FORWARD -m comment --comment awd-udp-v1 -j ACCEPT")
	before := f.mutations
	if _, e = changeUDP(state, addr, udpRequest{Action: "clear"}, f.run); e == nil || f.mutations != before {
		t.Fatal("unknown tagged rule touched", e)
	}
}

// The public endpoint must never expose an arbitrary command or Root consent.
func TestUDPPolicyHTTPAuthorizationAndLock(t *testing.T) {
	state := t.TempDir()
	a := &app{addr: "192.168.0.1:8765", state: state, password: "test"}
	handler := a.handler()
	request := func(method, body, cookie, origin string, header bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+a.addr+"/api/udp/config", strings.NewReader(body))
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "awd-session", Value: cookie})
		}
		if header {
			r.Header.Set("X-Desktop-Action", "1")
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := request("GET", "", "", "", false); w.Code != 401 {
		t.Fatal(w.Code)
	}
	cookie := a.cookieValue()
	if w := request("POST", `{"action":"clear"}`, cookie, "http://evil.invalid", true); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := request("POST", `{"action":"clear"}`, cookie, "", false); w.Code != 403 {
		t.Fatal(w.Code)
	}
	for _, body := range []string{`{"action":"root-enable"}`, `{"action":"root-disable"}`, `{"action":"shell"}`, `{"action":"add","mac":"02:11:22:33:44:55","command":"id"}`} {
		if w := request("POST", body, cookie, "http://"+a.addr, true); w.Code != 400 {
			t.Fatal(w.Code, w.Body)
		}
	}
	lock, e := acquireMaintenance(state)
	if e != nil {
		t.Fatal(e)
	}
	// v3.1: a maintenance conflict is reported as 409 with a readable reason,
	// not as a generic 403.
	if w := request("POST", `{"action":"clear"}`, cookie, "http://"+a.addr, true); w.Code != 409 {
		t.Fatal(w.Code)
	}
	lock.Close()
	a.auth.disabled = true
	if w := request("GET", "", "", "", false); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	// Password-free mode still requires same-origin mutation and a valid operation.
	if w := request("POST", `{"action":"clear"}`, "", "http://evil.invalid", true); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := request("POST", `{"action":"clear"}`, "", "", false); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := request("POST", `{"action":"root-enable"}`, "", "http://"+a.addr, true); w.Code != 400 {
		t.Fatal(w.Code, w.Body)
	}

	if _, e = os.Stat(filepath.Join(state, udpFile)); !os.IsNotExist(e) {
		t.Fatal(e)
	}
}

// Manual kernel integration test. Run only from a freshly created network
// namespace; compare namespace inode to the caller's original inode.
// This does not modify Android or the development machine network.
func TestUDPPolicyIsolatedKernel(t *testing.T) {
	old := os.Getenv("AWD_UDP_OUTER_NETNS")
	if old == "" {
		t.Skip("opt-in isolated kernel test")
	}
	now, e := os.Readlink("/proc/self/ns/net")
	if e != nil || now == old {
		t.Fatal("refusing host network mutation")
	}
	run := func(name string, args ...string) (string, error) {
		if name != "iptables" && name != "ip6tables" {
			return "", errors.New("unsupported")
		}
		b, e := exec.Command("/usr/sbin/"+name, args...).CombinedOutput()
		if e != nil {
			return "", fmt.Errorf("%s: %v", b, e)
		}
		return string(b), nil
	}
	for _, family := range []string{"iptables", "ip6tables"} {
		before, _, e := udpRules(run, family)
		if e != nil {
			t.Fatal(e)
		}
		if len(before) != 0 {
			t.Fatal("unexpected preexisting project rules")
		}
		e = udpProbe(run, family, "lo")
		if e != nil {
			t.Logf("%s: kernel MAC capability rejected without writes: %v", family, e)
			after, _, e := udpRules(run, family)
			if e != nil || len(after) != 0 {
				t.Fatal(after, e)
			}
			continue
		}
		t1 := udpTarget{MAC: "02:11:22:33:44:55", Interface: "lo"}
		if e = reconcileUDP(run, family, []udpTarget{t1}); e != nil {
			t.Fatal(e)
		}
		got, ordered, e := udpRules(run, family)
		if e != nil || !ordered || !udpSame(got, []udpTarget{t1}) {
			t.Fatal(got, e)
		}
		if e = reconcileUDP(run, family, nil); e != nil {
			t.Fatal(e)
		}
		t.Logf("%s: actual kernel insertion/readback/removal passed", family)
	}
}

func TestUDPPasswordFreeRealHandler(t *testing.T) {
	state, addr := t.TempDir(), testUDPAddress(t)
	a := &app{addr: addr, state: state}
	a.auth.disabled = true
	f := newFakeUDP()
	handler := a.udpConfigHandler(func(string) udpRunner { return f.run })
	request := func(method, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+addr+"/api/udp/config", strings.NewReader(body))
		if method == "POST" {
			r.Header.Set("Origin", "http://"+addr)
			r.Header.Set("X-Desktop-Action", "1")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := request("GET", ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if w := request("POST", `{"action":"add","mac":"02:11:22:33:44:55"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if w := request("GET", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "02:11:22:33:44:55") {
		t.Fatal(w.Code, w.Body)
	}
	if w := request("POST", `{"action":"clear"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if f.mutations != 4 {
		t.Fatal(f.mutations)
	}
}

func TestUDPRootProbeSelectsWorkingSUWithoutWrites(t *testing.T) {
	state := t.TempDir()
	first, second := "/system/bin/su", "/system/xbin/su"
	n := 0
	run := func(ctx context.Context, su, style, command, input string) (string, error) {
		n++
		if input != "" {
			t.Fatal("unexpected input")
		}
		if su == first {
			return "", errors.New("permission denied")
		}
		if command == "/system/bin/id -u" {
			if style == "magisk" {
				return "", errors.New("invalid uid/gid -c")
			}
			if style == "aosp" {
				return "0", nil
			}
		}
		if style != "aosp" || !strings.HasSuffix(command, " -w 2 -S FORWARD") {
			t.Fatal(su, style, command)
		}
		return "-P FORWARD ACCEPT\n", nil
	}
	if e := authorizeUDPRootWith(state, []string{first, second}, run); e != nil {
		t.Fatal(e)
	}
	if n != 5 || !udpRootEnabled(state) {
		t.Fatal(n)
	}
	b, e := os.ReadFile(filepath.Join(state, "udp-root.path"))
	if e != nil || string(b) != second+" aosp\n" {
		t.Fatal(string(b), e)
	}
}
func TestUDPRootProbeDistinguishesKernelFailure(t *testing.T) {
	state := t.TempDir()
	e := authorizeUDPRootWith(state, []string{"/system/bin/su"}, func(ctx context.Context, su, style, command, input string) (string, error) {
		if strings.HasSuffix(command, "id -u") {
			return "0", nil
		}
		return "", errors.New("Operation not permitted")
	})
	if e == nil || !strings.Contains(e.Error(), "已获得 Root") || udpRootEnabled(state) {
		t.Fatal(e)
	}
}
