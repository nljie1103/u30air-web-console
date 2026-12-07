<div align="center">

<img src="installer/assets/app-icon.png" width="108" alt="Android Web Desktop" />

# Android Web Desktop

**在浏览器中控制 Android，在 Windows 中轻松管理设备。**

适用于具有 ADB 调试能力的 Android 设备与随身 Wi-Fi，提供独立的局域网远程桌面和图形化设备管理器。

[![Release](https://img.shields.io/github/v/release/nljie1103/u30air-web-console?style=for-the-badge&color=2563eb)](https://github.com/nljie1103/u30air-web-console/releases/latest)
[![Build](https://img.shields.io/github/actions/workflow/status/nljie1103/u30air-web-console/release.yml?branch=main&style=for-the-badge)](https://github.com/nljie1103/u30air-web-console/actions)
[![Windows](https://img.shields.io/badge/Windows-x64-334155?style=for-the-badge)](https://github.com/nljie1103/u30air-web-console/releases/latest)
[![Android](https://img.shields.io/badge/Android-ARM64-16a34a?style=for-the-badge)](https://github.com/nljie1103/u30air-web-console/releases/latest)

**[下载独立 EXE](https://github.com/nljie1103/u30air-web-console/releases/latest/download/AndroidWebDesktopManager.exe)** · **[设备端安装包](https://github.com/nljie1103/u30air-web-console/releases/latest/download/android-web-desktop-arm64.zip)**

</div>

---

## ✨ 功能特性

<table>
<tr><td width="50%" valign="top">

**🖥️ Windows 设备管理器**

- Vue 3 / shadcn 风格，可折叠侧边栏
- USB、无线 ADB 与设备信息
- 一键安装官方 ADB 工具
- APK 下载、安装与应用管理
- 网页服务部署、升级和卸载

</td><td width="50%" valign="top">

**📱 Android 网页控制台**

- 浏览器远程屏幕、点击与滑动
- 应用列表、名称及可用图标
- APK 直链安装与本地上传
- CPU、内存、存储和运行时间
- 可选密码、在线更新与电源控制

</td></tr>
</table>

---

## 💻 系统要求

| 环境 | 要求 |
|:---|:---|
| Windows 管理器 | Windows 10 / 11 x64；使用系统 Microsoft WebView2，缺失时可下载安装 |
| Android 设备端 | ARM64、已授权的 ADB Shell、设备上的私有局域网 IPv4 |
| 浏览器 | 能访问设备局域网地址的现代浏览器 |
| 网络 | 初次下载 ADB、在线更新及链接安装 APK 需要互联网 |

已在中兴 U30 Air（Android 13、ARM64）上验证过项目的基础远程桌面功能。其他型号须满足上述条件，具体权限与兼容性取决于系统固件；当前设备端未提供 32 位 ARM 或 x86 二进制。

> [!IMPORTANT]
> 本项目的 8765 控制台使用 HTTP，仅应在可信局域网使用，不应映射至公网。关闭访问密码后，所有能访问管理地址的用户都可控制设备；网页 APK 安装开关并不替代身份认证。危险设备操作确认框显示原设备序列号；设备离线或切换会取消操作。首次部署需要正常授权 ADB，核心功能不主动请求 Root；部分电源、安装及系统操作仍可能受到固件权限限制。

---

## 📥 下载与快速开始

| 文件 | 用途 |
|:---|:---|
| [Windows 独立 EXE](https://github.com/nljie1103/u30air-web-console/releases/latest/download/AndroidWebDesktopManager.exe) | 推荐：直接运行单文件 EXE，自动释放内置业务后端 |
| [Android ARM64 ZIP](https://github.com/nljie1103/u30air-web-console/releases/latest/download/android-web-desktop-arm64.zip) | 设备端服务与命令行部署脚本 |

1. 打开 Windows 管理器；如未发现 ADB，点击「一键安装 ADB」，自动下载 Google 官方工具，无需修改 PATH。
2. 连接设备并授权 USB 调试，或连接已启用 TCP ADB 的局域网设备。
3. 在「部署与更新」选择实际热点网关地址，选择是否启用网页密码，再安装最新版。
4. 安装完成后访问设备的 8765 端口，例如 [http://192.168.0.1:8765/](http://192.168.0.1:8765/)。

管理地址应以设备自身的局域网网卡为准，不能将移动网络动态 IP 当成固定热点网关。升级已部署服务时默认保留原有访问密码设置和已知端口。若部署失败会尝试恢复原版本、原监听地址与认证配置；恢复未通过时保留备份并阻止覆盖，需先检查设备端恢复标记和日志。

<details>
<summary><strong>Linux / macOS：使用命令行部署</strong></summary>

预先安装 ADB、连接并授权设备；使用 Bash 执行脚本。解压 Android ARM64 安装包后执行：

```bash
bash installer/install_linux_mac.sh
```

也可以在命令行指定设备序列号、局域网 IPv4 和端口。脚本为独立部署路径；Windows 管理器提供更完整的健康检查及恢复流程。

</details>

---

## 📦 应用安装器

无需维护应用商店目录，直接使用可信来源的 APK 下载地址或本地文件。

| 安装入口 | 下载网络 | 安装方式 |
|:---|:---|:---|
| Windows · 下载并安装 | 电脑网络 | ADB |
| Windows · 本地 APK | 无需下载 | ADB |
| 8765 · 设备下载并安装 | Android 设备网络 | Android 包管理器 |
| 8765 · 上传本地 APK | 浏览器已有文件 | Android 包管理器 |

Windows 中进入「应用管理 → APK 安装器」。网页端先启用「APK 安装器」中的独立开关，再输入 HTTPS 下载直链或上传文件。

> [!NOTE]
> 当前支持不超过 128 MiB 的普通单文件 APK。直链需使用 HTTPS（443 端口）；设备下载不允许访问私有及保留地址。如果设备不能访问 GitHub，请改用电脑下载或浏览器上传。APK 需与设备系统、架构及已安装应用签名匹配。不会自动卸载旧应用，也不直接支持 XAPK、APKS、APKM 或 GitHub Release 页面解析。

---

## 🎮 使用指南

### 远程桌面

应用名称和图标优先通过 Android PackageManager 获取；系统不支持辅助组件时回退到 APK 资源表解析，仍无法读取时显示字母占位。辅助组件随服务二进制内置，不额外安装应用或申请 Root。

页面提供自动刷新截图、点击、手势、全屏以及返回、主页、最近任务、唤醒和熄屏。独立 noVNC 为可选外部服务，不随本项目安装。

<details>
<summary><strong>中兴 U30 Air 桌面操作</strong></summary>

部分固件的 Launcher 没有桌面壁纸，只显示搜索框及短信快捷方式。黑色背景通常属于系统桌面的正常表现。先点击「主页」，然后从屏幕底部向上滑动（或点击「↑ 上滑」），即可尝试打开应用列表。

</details>

### 访问设置

首次安装可选择免密码，开启时允许自定义任意非空密码。后续可在 Windows「部署与更新」或网页「访问密码」中修改。密码变更会使旧网页登录会话失效。密码登录设有共享失败尝试预算，连续失败后需短暂等待，不限制用户自选非空密码。

网页端重启及关机需要确认。设备彻底关机后热点也会断开，不能依靠网页重新开机。

### 客户端 UDP 限制（可选）

在 Windows「部署与更新」或网页的「客户端 UDP 限制」中检测防火墙，选择邻居或手动输入客户端 MAC，并添加/解除单独规则。默认无规则。仅限制网页监听地址所在局域网接口进入 FORWARD 的 IPv4/IPv6 UDP，不清空防火墙、不修改默认策略；发往路由器本机的 DNS/DHCP 不直接经过这些规则。外部 DNS、QUIC、音视频、游戏等 UDP 流量可能受影响。

- 需要现有防火墙修改权限（CAP_NET_ADMIN）与 IPv4/IPv6 MAC 匹配支持。普通 ADB Shell 如无权限，功能不会启用；可从 Windows 显式授权设备已有的 su 工具，不自动 Root。网页防火墙管理遵循控制台现有认证设置，免密码模式同样可用；Root 授权入口仍在 Windows 管理器。
- 两端使用同一设备配置。命中数为内核规则计数，可能在规则重建或重启后清零；邻居缓存不代表完整在线设备列表。随机 MAC 变化后需重新设置。
- 服务就绪后尝试在维护锁内恢复保存的规则（开机期间可能有未限制的短暂窗口，不是网络 kill switch）；开机恢复依赖设备自启成功与防火墙权限。若热点接口改变，先解除旧规则再迁移；降级前清除规则并关闭 Root 管理。卸载会尝试安全清除本项目规则，失败时拒绝卸载以保留恢复入口。
- Android 硬件/eBPF 转发、厂商私有加速和 TCP WebRTC 可能不经过这些规则。仅显示规则安装一致及计数，不保证完全防泄露；须用实际客户端测试。项目不会自动关闭系统加速。

### 应用与界面

网页使用左侧功能分类栏，移动端改为顶部横向分类。普通应用支持长按、右键或「⋯」菜单卸载；系统应用不通过网页卸载。Windows 读取真实 Android 应用名称和图标，并在无法读取时保留包名。正式独立 EXE 内置轻量图标读取组件，未部署网页服务也可尝试获取图标。Windows「部署与更新」分为安装与更新、服务设置、网络隐私。

### 设备开机自启

默认关闭，控制的是 Android 设备的网页服务，而不是 Windows 客户端。

- 首次部署可勾选「安装后开启设备开机自启」，选择普通或 Magisk 方式。已有设备可在 Windows「服务设置」或网页「服务设置」直接开启、关闭。
- 普通方式自动安装/更新同签名辅助 APK，并自动执行本机 ADB 检测；不主动申请通知权限，成功后关闭辅助页面。只有 Android 真正要求 ADB 授权时才需要确认。保留已有应用数据与密钥；更新服务不会主动清除授权。
- 可选 Magisk 方式需要设备已有 Root，首次通过 Windows 显式配置。项目只安装自己的 `/data/adb/service.d/jiuliu-awd-boot.sh`，并验证启动身份为 UID/GID 2000、Shell SELinux 域及无额外 Linux capabilities。成功配置后网页也可选择该方式；无需辅助 APK 或本机 ADB。旧 Magisk 不支持严格降权时会拒绝配置。可在 Windows 移除专用脚本。
- 两端共享设备配置；关闭不停止当前服务。切换 Magisk 后可以卸载普通辅助 APK；恢复普通方式时会自动准备它。降级到不支持 Magisk 自启的版本前须先移除脚本。

> [!IMPORTANT]
> 普通方式依赖固件开机广播与重启后本机 ADB（127.0.0.1:5555）可用，不自动开启调试、不绕过系统授权。Magisk 方式依赖已有授权及兼容的降权能力，不能仅凭安装 Magisk APK 判断已 Root。实际恢复须在对应真机冷启动验证。两种方式都不是常驻进程守护，也不改变网页认证配置。


### 升级与卸载

通过 Windows「部署与更新」或 8765「检查更新」获取 GitHub 最新版。更新包使用 HTTPS 与 SHA256 校验；Windows 和网页的更新流程具有健康检查及恢复机制。由旧版本升级至 v3 时，推荐通过 Windows 管理器或命令行部署，以完整应用新版事务与启动脚本。

> [!WARNING]
> 卸载网页服务会删除本项目的设备端配置、密码、版本文件与日志，不会自动卸载其他 Android 应用。系统组件停用可能影响设备正常使用，操作前应核实用途。

---

## 🏗️ 技术架构

```mermaid
flowchart LR
    A["Windows 管理器<br/>Wails · Vue 3"] --> B["Python · ADB"]
    B --> C["Android 设备"]
    D["手机 / 电脑浏览器"] --> E["Go HTTP 服务 · 8765"]
    E --> C
```

| 层级 | 技术 | 用途 |
|:---|:---|:---|
| Windows 窗口 | Wails 2 / Microsoft WebView2 | 内嵌前端，不依赖外部浏览器 |
| 桌面界面 | Vue 3 / TypeScript / Lucide | shadcn 风格交互组件 |
| 桌面后端 | Python / 私有进程管道 / ADB | 设备管理与部署 |
| Android 服务 | Go / ARM64 | HTTP 接口、截图、系统调用 |
| 网页界面 | HTML / CSS / JavaScript | 局域网远程控制 |

Windows 使用系统 WebView2，不再捆绑 Chromium 或 Qt。管理界面直接加载内置资源，无本机 HTTP 服务，也不启动外部 Edge 浏览器。业务后端随 EXE 提供，无需安装 Python。缺少 WebView2 时会提示下载微软官方运行库；运行库由系统单独管理。

### 项目结构

```text
.
├── .github/workflows/       # CI 与 Release
├── installer/              # Windows 客户端
│   ├── frontend/           # Vue 3 界面
│   ├── host/               # Wails / WebView2 窗口
│   ├── worker.py           # 私有进程管道后端
│   ├── assets/             # 应用图标
│   ├── apk.py              # APK 下载与安装
│   ├── bridge.py           # 业务接口
│   └── tests/              # 客户端回归测试
├── web-console/            # Android 网页服务
│   ├── web/                # 控制台界面
│   ├── deploy/             # 安装脚本
│   ├── apk.go              # 设备端 APK 安装
│   ├── native-icons/       # Android 图标渲染辅助组件
│   └── version.json        # 发布版本及说明
├── .gitignore
└── README.md
```

---

## 💾 数据与配置

| 数据 | 位置与保留方式 |
|:---|:---|
| Windows 管理器配置 | 当前用户 LOCALAPPDATA 下 AndroidWebDesktop/manager-settings.json |
| Windows 官方 ADB | 同目录 platform-tools/ 或独立版本目录 |
| Android 服务 | /data/local/tmp/android-web-desktop/ |
| Android 密码及安装开关 | 设备端服务目录下的 auth.json、password.txt、apk-install.enabled |
| 设备日志 | 设备端 server.log；Windows 运行日志保留在当前会话 |
| 下载与上传 APK | 临时文件，正常完成或失败后清理 |

备份设备端配置时应妥善保管密码文件；本项目没有外部数据库。

---

## 🛠️ 开发与构建

<details>
<summary><strong>Windows 客户端</strong></summary>

需要 Windows、Go 1.26 或更新版本（正式发布用 1.27.4）、Node.js 22 和 Python 3.12。使用 PowerShell：

```powershell
npm ci --prefix installer/frontend
npm run build --prefix installer/frontend
python -m pip install pyinstaller==6.22.3
python -m unittest discover -s installer/tests -p "test_manager_*.py"
New-Item -ItemType Directory -Force installer/host/build/frontend
Copy-Item installer/frontend/dist/* installer/host/build/frontend -Recurse -Force
# 先编译随 Windows 客户端发布的 Android ARM64 维护组件。
New-Item -ItemType Directory -Force installer/build | Out-Null
$env:GOOS = "linux"
$env:GOARCH = "arm64"
$env:CGO_ENABLED = "0"
Push-Location web-console
try {
    go build -trimpath -ldflags "-s -w" -o ../installer/build/awd-maintenance maintenance_tool.go device_job.go transaction.go cli_deploy.go service.go auth_config.go boot.go boot_magisk.go udp_policy.go
    if ($LASTEXITCODE -ne 0) { throw "Android maintenance helper build failed" }
} finally {
    Pop-Location
    Remove-Item Env:GOOS,Env:GOARCH -ErrorAction SilentlyContinue
}
python -m PyInstaller --add-data "web-console/boot-helper/awd-boot-helper.apk:." --add-data "installer/build/awd-maintenance:." --onefile --console --name worker --distpath installer/host/build installer/worker.py
Set-Location installer/host
go run ./resources
$env:CGO_ENABLED = "0"
go build -trimpath -tags desktop,production -ldflags "-s -w -H windowsgui" -o AndroidWebDesktopManager.exe .
```

</details>

<details>
<summary><strong>Android ARM64 服务</strong></summary>

需要 Go 1.26 或更新版本；正式发布使用 Go 1.27.4：

```bash
cd web-console
go test ./...
VERSION=$(jq -r .version version.json)
# Go-only build (static APK icon fallback)
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o desktopd .
# Official build: compile the tiny DEX helper with Android SDK first.
ANDROID_JAR="$ANDROID_HOME/platforms/android-35/android.jar" D8="$ANDROID_HOME/build-tools/35.0.0/d8" bash native-icons/build.sh
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -tags nativeicons -trimpath -ldflags "-s -w -X main.version=$VERSION" -o desktopd .
```

</details>

开机辅助 APK 使用离线签名，公开 APK 仅作为必要的发行输入保留；CI 使用 Android SDK 34、Java 21 重新编译并逐字节验证 DEX 与清单，同时校验签名证书。维护者更新 APK 时须使用同一专用签名密钥，密钥不进入仓库。

正式版本由 GitHub Actions 构建，并执行前端交互、WebView2 窗口、ADB、Go 并发及版本一致性测试。

维护事务采用设备端独立暂存目录及排他锁。遇到设备连接中断或恢复标记时，请勿重复安装或手动删除备份。v3.0.0 及更早的客户端和 CLI 不具备新版互斥协议，禁止与新版同时执行维护。新版会在检查到旧共享暂存或备份时拒绝写入并保留原文件；无法限制已授权的旧 ADB 程序直接写入设备文件。请使用同版本或支持设备事务协议的管理器。查看 [构建记录](https://github.com/nljie1103/u30air-web-console/actions) 与 [更新记录](https://github.com/nljie1103/u30air-web-console/releases)。

---

## 📮 反馈与第三方声明

发现问题时请通过 [GitHub Issues](https://github.com/nljie1103/u30air-web-console/issues) 反馈，附上软件版本、设备型号与相关日志（请隐藏密码及敏感地址）。

第三方组件：[Windows 客户端](installer/THIRD_PARTY_NOTICES.md) · [Android 服务](web-console/THIRD_PARTY_NOTICES.md)

<div align="center">

**Android Web Desktop** · [项目主页](https://github.com/nljie1103/u30air-web-console)

</div>
