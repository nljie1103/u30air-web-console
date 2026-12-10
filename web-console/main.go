package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync/atomic"
	"time"
)

var version = "dev"

const repo = "nljie1103/u30air-web-console"
const assetName = "android-web-desktop-arm64.zip"
const stateDefault = "/data/local/tmp/android-web-desktop"
const maxPackageSize = 35 << 20
const maxScreenSize = 20 << 20

func main() {
	addr := flag.String("listen", "192.168.0.1:8765", "设备局域网 IP:端口")
	state := flag.String("state-dir", stateDefault, "程序数据目录")
	helper := flag.Bool("update-helper", false, "内部更新进程")
	updateStage := flag.String("update-stage", "", "更新独立暂存目录")
	parentPID := flag.Int("parent-pid", 0, "更新进程父 PID")
	parentStart := flag.String("parent-start", "", "更新父进程启动标识")
	serviceAction := flag.String("service-action", "", "内部服务控制")
	checkVersion := flag.String("check-health", "", "等待指定版本就绪")
	submitJob := flag.String("submit-job", "", "提交设备端维护事务")
	runJob := flag.String("run-job", "", "执行设备端维护事务")
	waitJob := flag.String("wait-job", "", "等待设备端维护事务")
	previous := flag.String("previous", "", "上一版本相对路径")
	expected := flag.String("expected", "", "目标版本")
	udpAction := flag.String("udp-action", "", "设备 UDP 管理")
	udpMAC := flag.String("udp-mac", "", "客户端 MAC")
	udpNote := flag.String("udp-note", "", "客户端备注")
	appMetadataPackage := flag.String("app-metadata", "", "读取已安装应用的图标及名称")
	bootAction := flag.String("boot-action", "", "设备开机启动控制")
	showVersion := flag.Bool("version", false, "显示版本")
	flag.Parse()
	if *appMetadataPackage != "" {
		if !packageRe.MatchString(*appMetadataPackage) {
			log.Fatal("invalid package")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var store metadataStore
		m := store.get(ctx, *state, *appMetadataPackage)
		if e := json.NewEncoder(os.Stdout).Encode(map[string]any{"package": m.Package, "label": m.Label, "icon": m.Icon}); e != nil {
			log.Fatal(e)
		}
		return
	}
	if *udpAction != "" {
		result, e := runUDPAction(*state, *udpAction, *udpMAC, *udpNote)
		if e != nil {
			log.Fatal(e)
		}
		if e = json.NewEncoder(os.Stdout).Encode(result); e != nil {
			log.Fatal(e)
		}
		return
	}
	if *bootAction != "" {
		result, err := runBootAction(*state, *bootAction)
		if err != nil {
			log.Fatal(err)
		}
		if err = json.NewEncoder(os.Stdout).Encode(result); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *showVersion {
		fmt.Println(version)
		return
	}
	if handled, err := handleJobCommand(*state, *submitJob, *runJob, *waitJob); handled {
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	ip, port, e := net.SplitHostPort(*addr)
	if e != nil {
		log.Fatal(e)
	}
	n, portErr := strconv.Atoi(port)
	if portErr != nil || n < 1024 || n > 65535 || strconv.Itoa(n) != port {
		log.Fatal("无效监听端口")
	}
	parsed := net.ParseIP(ip)
	if parsed == nil || parsed.To4() == nil || !parsed.IsPrivate() || parsed.IsLoopback() || parsed.IsUnspecified() {
		log.Fatal("请指定设备的私有局域网 IPv4；不允许绑定公网或所有网卡")
	}
	if *helper {
		updateHelper(*addr, *state, *previous, *expected, *updateStage, *parentPID, *parentStart)
		return
	}
	if *serviceAction != "" {
		if err := serviceControl(*state, *serviceAction); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *checkVersion != "" {
		if !waitManagedHealth(*state, *addr, *checkVersion, 0, 20) {
			log.Fatal("服务健康检查失败")
		}
		return
	}
	if err := os.MkdirAll(*state, 0700); err != nil {
		log.Fatal(err)
	}
	var startupLock *os.File
	var err error
	if os.Getenv("AWD_MANAGED_START_FD") == "3" {
		startupLock, err = inheritedMaintenance(*state, 3)
	} else {
		startupLock, err = acquireWriteMaintenance(*state)
	}
	if err != nil {
		log.Fatal("startup maintenance:", err)
	}
	defer startupLock.Close()
	daemonLock, err := lockFile(*state, "server.lock")
	if err != nil {
		log.Fatal("another managed service is running:", err)
	}
	defer daemonLock.Close()
	githubClient, err := githubHTTPClient()
	if err != nil {
		log.Fatal("GitHub HTTPS 信任配置错误：", err)
	}
	legacyPassword := passwordAt(*state)
	authCfg, err := loadAuthConfig(*state, legacyPassword)
	if err != nil {
		log.Fatal("设备登录配置无效：", err)
	}
	a := &app{addr: *addr, state: *state, password: legacyPassword, httpClient: githubClient}
	a.auth.password = authCfg.Password
	a.auth.disabled = !authCfg.Enabled
	if err := writeServiceIdentity(*state); err != nil {
		log.Fatal(err)
	}
	if exe, err := os.Readlink("/proc/self/exe"); err == nil && servicePath(*state, exe) {
		if err = syncServiceScripts(*state); err != nil {
			log.Fatal("更新管理脚本失败：", err)
		}
	}
	var serverReady atomic.Bool
	if err := startLocalHealth(*state, &serverReady); err != nil {
		log.Fatal("cannot launch local readiness check: ", err)
	}
	if err := startupLock.Close(); err != nil {
		log.Fatal(err)
	}
	server := &http.Server{Addr: *addr, Handler: a.handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 100 * time.Second, IdleTimeout: 20 * time.Second, MaxHeaderBytes: 8192}
	for {
		listener, err := net.Listen("tcp", *addr)
		if err != nil {
			serverReady.Store(false)
			log.Printf("等待局域网 IP %s：%v", *addr, err)
			time.Sleep(3 * time.Second)
			continue
		}
		serverReady.Store(true)
		go func() {
			if err := refreshBootCompanionAfterReady(*state); err != nil {
				log.Printf("自启辅助组件更新未完成：%v", err)
			}
		}()
		go func() {
			if err := restoreUDPAfterReady(*state, *addr); err != nil {
				log.Printf("UDP 规则恢复未完成：%v", err)
			}
		}()
		log.Printf("Android Web Desktop %s listening %s", version, *addr)
		log.Fatal(server.Serve(listener))
	}
}
