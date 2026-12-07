"""Android ADB device discovery and device-management operations.

All Android commands use fixed argument arrays, never a user-supplied shell.
"""
from __future__ import annotations

import ipaddress
import json
import shlex
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
from dataclasses import dataclass
from concurrent.futures import ThreadPoolExecutor


DATA_DIR = "/data/local/tmp/android-web-desktop"
PKG_RE = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)+$")
VERSION_RE = re.compile(r"^releases/(\d+\.\d+\.\d+)/desktopd$")
# Conservative denylist for packages that may remove boot, network, UI or ADB access.
# Not exhaustive: platform-specific safety is enforced by explicit UI confirmation too.
CRITICAL_EXACT = frozenset({
    "android",
    "com.android.systemui",
    "com.android.settings",
    "com.android.shell",
    "com.android.phone",
    "com.android.bluetooth",
    "com.android.keychain",
    "com.android.externalstorage",
    "com.android.nfc",
    "com.android.carrierconfig",
    "com.android.tethering",
    "com.android.adbd",
    "com.android.launcher",
    "com.android.launcher3",
    "com.android.webview",
    "com.android.networkstack",
    "com.android.permissioncontroller",
    "com.android.packageinstaller",
    "com.android.captiveportallogin",
    "com.android.inputdevices",
    "com.android.documentsui",
    "com.google.android.gms",
    "com.google.android.gsf",
    "com.google.android.webview",
    "com.google.android.networkstack",
    "com.google.android.tethering",
    "com.google.android.permissioncontroller",
    "com.google.android.packageinstaller",
    "com.google.android.apps.nexuslauncher",
    "com.google.android.setupwizard",
    "com.google.android.inputmethod.latin",
})
CRITICAL_PREFIXES = (
    "android.",
    "com.android.providers.",
    "com.google.android.providers.",
    "com.android.server.",
    "com.android.networkstack.",
    "com.google.android.networkstack.",
    "com.android.telephony.",
    "com.android.wifi.",
    "com.android.inputmethod.",
    "com.android.permissioncontroller.",
    "com.google.android.permissioncontroller.",
    "com.google.android.gms.",
)



class ADBError(RuntimeError):
    pass


@dataclass(frozen=True)
class Device:
    serial: str
    state: str
    detail: str = ""


ADB_DISTRIBUTION = ("adb.exe", "AdbWinApi.dll", "AdbWinUsbApi.dll")
ADB_DIRECTORY_RE = re.compile(r"platform-tools(?:-[0-9a-f]{32})?")


def managed_adb_candidates(base: Path) -> list[Path]:
    """Recover complete published distributions even if settings were lost."""
    complete = []
    try:
        for directory in base.iterdir():
            if not ADB_DIRECTORY_RE.fullmatch(directory.name) or not directory.is_dir() or directory.is_symlink():
                continue
            try:
                for name in ADB_DISTRIBUTION:
                    with (directory / name).open("rb") as stream:
                        if stream.read(2) != b"MZ":
                            raise ValueError("incomplete Windows distribution")
                complete.append((directory.stat().st_mtime_ns, directory.name, directory / "adb.exe"))
            except (OSError, ValueError):
                continue
    except OSError:
        pass
    return [item[2] for item in sorted(complete, reverse=True)]


def locate_adb() -> Path | None:
    exe_dir = Path(sys.executable).parent if getattr(sys, "frozen", False) else Path(__file__).resolve().parent
    if getattr(sys, "frozen", False) and os.environ.get("AWD_MANAGER_DIR"):
        directory = Path(os.environ["AWD_MANAGER_DIR"])
        if directory.is_absolute():
            exe_dir = directory
    candidates = [
        exe_dir / "adb.exe",
        exe_dir / "platform-tools" / "adb.exe",
        *managed_adb_candidates(Path(os.environ.get("LOCALAPPDATA", str(Path.home()))) / "AndroidWebDesktop"),
        Path.home() / "AppData" / "Local" / "Android" / "Sdk" / "platform-tools" / "adb.exe",
    ]
    found = shutil.which("adb")
    if found:
        candidates.append(Path(found))
    return next((p for p in candidates if p.is_file()), None)


def run_command(args: list[str], timeout: int = 20) -> str:
    options = {"capture_output": True, "text": True, "encoding": "utf-8", "errors": "replace", "timeout": timeout}
    if sys.platform == "win32":
        options["creationflags"] = subprocess.CREATE_NO_WINDOW
    try:
        res = subprocess.run(args, **options)
    except (OSError, subprocess.TimeoutExpired) as exc:
        raise ADBError(f"执行 ADB 失败：{exc}") from exc
    out = ((res.stdout or "") + "\n" + (res.stderr or "")).strip()
    if res.returncode != 0:
        raise ADBError(out or f"ADB 返回错误码 {res.returncode}")
    return out


def parse_devices(output: str) -> list[Device]:
    found: list[Device] = []
    states = {"device", "unauthorized", "offline", "recovery", "bootloader", "sideload"}
    for line in output.splitlines():
        parts = line.strip().split(maxsplit=2)
        if len(parts) >= 2 and parts[1] in states:
            found.append(Device(parts[0], parts[1], parts[2] if len(parts) > 2 else ""))
    return found


def validate_lan_endpoint(value: str) -> str:
    match = re.fullmatch(r"(\d{1,3}(?:\.\d{1,3}){3})(?::(\d{1,5}))?", value.strip())
    if not match:
        raise ValueError("请输入局域网 IPv4 地址，例如 192.168.1.20:5555")
    ip = ipaddress.ip_address(match.group(1))
    if not isinstance(ip, ipaddress.IPv4Address) or not is_rfc1918(str(ip)):
        raise ValueError("仅允许私有局域网 IPv4 地址")
    port = int(match.group(2) or 5555)
    if not 1 <= port <= 65535:
        raise ValueError("无效端口")
    return f"{ip}:{port}"


# Android devices expose several networks, including cellular interfaces with
# RFC1918 addresses. Those are NOT LAN management addresses.
CELLULAR_IFACE_PREFIXES = (
    "rmnet", "ccmni", "pdp", "wwan", "cell", "radio", "clat", "v4-rmnet",
    "tun", "tap", "wg", "ipsec", "vti", "ppp", "veth", "dummy",
)
HOTSPOT_IFACE_PREFIXES = ("ap", "softap", "swlan", "wlan", "br", "bridge", "eth")
USB_IFACE_PREFIXES = ("rndis", "usb", "ncm")

def is_rfc1918(address: str) -> bool:
    try:
        value = ipaddress.IPv4Address(address)
    except ipaddress.AddressValueError:
        return False
    return any(value in ipaddress.ip_network(net) for net in (
        "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"
    ))

def parse_network_addresses(output: str) -> list[dict[str, str]]:
    """Return assigned IPv4 addresses ranked by management suitability.

    Carrier PDP interfaces commonly have changing 10.x IPs and must not be
    suggested as hotspot gateway addresses.
    """
    addresses: list[dict[str, str]] = []
    seen: set[str] = set()
    for line in output.splitlines():
        match = re.search(
            r"^\s*\d+:\s+([^\s:]+)\s+inet\s+(\d{1,3}(?:\.\d{1,3}){3})/\d+",
            line,
        )
        if not match:
            continue
        iface, value = match.group(1).split("@", 1)[0].lower(), match.group(2)
        if not is_rfc1918(value) or value in seen:
            continue
        seen.add(value)
        if iface.startswith(CELLULAR_IFACE_PREFIXES):
            role = "蜂窝/隧道"
        elif iface.startswith(USB_IFACE_PREFIXES):
            role = "USB 网络"
        elif iface.startswith(HOTSPOT_IFACE_PREFIXES):
            role = "热点/局域网"
        else:
            role = "其他网络"
        addresses.append({"ip": value, "interface": iface, "role": role})

    def ranking(entry: dict[str, str]) -> tuple[int, str]:
        ip, role = entry["ip"], entry["role"]
        if role == "蜂窝/隧道":
            return (-1, ip)
        last_octet = int(ip.split(".")[-1])
        score = (400 if ip == "192.168.0.1" else
                 220 if last_octet == 1 else 0)
        if role == "热点/局域网":
            score += 100
        elif role == "USB 网络":
            score += 40
        if ip.startswith("192.168."):
            score += 70
        return (score, ip)

    return sorted(addresses, key=ranking, reverse=True)

def parse_lan_ips(output: str) -> list[str]:
    """Only LAN-side interfaces are suitable for user HTTP endpoints."""
    return [
        entry["ip"] for entry in parse_network_addresses(output)
        if entry["role"] != "蜂窝/隧道"
    ]


def read_running_listener(adb, serial: str) -> str:
    """One remote snapshot: validate current target, executable, argv and PID start."""
    script = r"""set -eu
base=__BASE__
pid=$(cat "$base/server.pid")
case "$pid" in ''|*[!0-9]*) exit 1 ;; esac
[ "$pid" -gt 1 ]
exe=$(readlink "/proc/$pid/exe")
link=$(readlink "$base/current")
stat=$(cat "/proc/$pid/stat")
identity=-
if [ -e "$base/server.identity" ]; then identity=$(cat "$base/server.identity"); fi
printf '%s\n' "$pid" "$exe" "$link" "$stat" "$identity"
cat "/proc/$pid/cmdline"
printf '\n'
cat "/proc/$pid/stat"
readlink "/proc/$pid/exe"
cat "$base/server.pid"
""".replace("__BASE__", shlex.quote(DATA_DIR))
    raw = adb.shell(serial, "sh", "-c", shlex.quote(script), timeout=8)
    try:
        pid, exe, link, stat, identity, command, stat_again, exe_again, pid_again = raw.splitlines()
        match = VERSION_RE.fullmatch(link)
        if not match or exe != DATA_DIR + "/" + link or exe_again != exe or pid_again != pid:
            raise ValueError("invalid release identity")
        if not pid.isascii() or not pid.isdecimal() or not 1 < int(pid) < 2**31:
            raise ValueError("invalid PID")
        def start_time(value):
            tail = value.rsplit(")", 1)[1].split()
            if len(tail) < 20 or tail[0] == "Z" or not tail[19].isdigit():
                raise ValueError("invalid proc stat")
            return tail[19]
        started = start_time(stat)
        if started != start_time(stat_again):
            raise ValueError("PID reused")
        major = int(match.group(1).split(".")[0])
        if major >= 3:
            if json.loads(identity) != {"PID":int(pid),"Start":started,"Exe":exe}:
                raise ValueError("identity record mismatch")
        args = command.rstrip("\x00").split("\x00")
        if len(args) != 5 or args[0] not in (DATA_DIR + "/current", exe) or args[1] != "-listen" or args[3:] != ["-state-dir",DATA_DIR]:
            raise ValueError("service argv mismatch")
        host, sep, port = args[2].partition(":")
        if not sep or not is_rfc1918(host) or not port.isascii() or not port.isdecimal() or not 1024 <= int(port) <= 65535:
            raise ValueError("invalid listener")
        return f"{host}:{int(port)}"
    except (ValueError, TypeError, IndexError, KeyError) as exc:
        raise ADBError("无法确认服务进程身份或监听地址") from exc


class ADB:
    def __init__(self, adb_path: str | Path):
        path = Path(adb_path)
        if not path.is_file():
            raise ADBError(f"找不到 adb.exe：{path}")
        self.executable = str(path)

    def call(self, *args: str, timeout: int = 20) -> str:
        return run_command([self.executable, *[str(a) for a in args]], timeout=timeout)

    def devices(self) -> list[Device]:
        return parse_devices(self.call("devices", "-l", timeout=12))

    def connect(self, endpoint: str) -> str:
        address = validate_lan_endpoint(endpoint)
        return self.call("connect", address, timeout=15)

    def selected(self, serial: str, *args: str, timeout: int = 20) -> str:
        return self.call("-s", serial, *args, timeout=timeout)

    def shell(self, serial: str, *args: str, timeout: int = 20) -> str:
        return self.selected(serial, "shell", *args, timeout=timeout)

    def getprop(self, serial: str, key: str) -> str:
        return self.shell(serial, "getprop", key).strip() if key else ""

    def device_info(self, serial: str) -> dict:
        """Read properties in one ADB call and fetch network/version concurrently.

        Previously this made eight sequential getprop subprocess calls, followed
        by two further calls. Wireless ADB could make each one take seconds.
        """
        props = {
            "manufacturer": "ro.product.manufacturer",
            "brand": "ro.product.brand",
            "model": "ro.product.model",
            "android": "ro.build.version.release",
            "sdk": "ro.build.version.sdk",
            "abi": "ro.product.cpu.abi",
            "build": "ro.build.display.id",
            "serial": "ro.serialno",
        }
        def props_request() -> dict[str, str]:
            output = self.shell(serial, "getprop", timeout=12)
            lines = re.findall(r"^\[([^\]]+)\]: \[(.*)\]\s*$", output, re.MULTILINE)
            mapping = dict(lines)
            return {name: mapping.get(key, "未知") for name, key in props.items()}

        def network_request() -> list[dict[str, str]]:
            return parse_network_addresses(
                self.shell(serial, "ip", "-o", "-4", "addr", "show", timeout=9)
            )

        def version_request() -> tuple[str | None, str]:
            # A single, successful filesystem snapshot is required to distinguish
            # confirmed absence, broken pointers and unreadable installation state.
            script = r"""# AWD_INSTALL_STATE
set -eu
base=__BASE__
if entries=$(ls -a "$base" 2>/dev/null); then
  printf 'dir\n%s\n--AWD-END--\n' "$entries"
  if [ -L "$base/current" ]; then
    link=$(readlink "$base/current")
    if [ -f "$base/current" ] && [ -x "$base/current" ]; then
      printf 'exec\n%s\n' "$link"
    else
      printf 'broken\n%s\n' "$link"
    fi
  else
    printf 'none\n'
  fi
else
  printf 'parent\n'
  ls -a "$(dirname "$base")"
fi
""".replace("__BASE__", shlex.quote(DATA_DIR))
            try:
                lines = self.shell(serial,"sh","-c",shlex.quote(script),timeout=8).splitlines()
                if lines[0] == "parent":
                    entries = set(lines[1:])
                    if {".",".."} <= entries and DATA_DIR.rsplit("/",1)[1] not in entries:
                        return None,"absent"
                elif lines[0] == "dir":
                    boundary = lines.index("--AWD-END--")
                    entries = set(lines[1:boundary])
                    tail = lines[boundary+1:]
                    if not {".",".."} <= entries or "deployment-recovery" in entries or any(x.endswith((".rollback",".before-edit")) for x in entries):
                        return None,"unknown"
                    if len(tail)==2 and tail[0]=="exec" and "current" in entries:
                        match = VERSION_RE.fullmatch(tail[1])
                        if match:
                            return match.group(1),"installed"
                    if tail == ["none"] and not entries - {".","..","update.lock","server.lock","server.log","update.log"}:
                        return None,"absent"
            except (ADBError,OSError,ValueError,IndexError):
                pass
            return None,"unknown"

        def listener_request() -> str:
            return read_running_listener(self, serial)

        # Connections may be slower than the desktop UI, but Python bridge
        # invocation happens off the UI thread and these calls can overlap.
        values = {"adb_serial": serial}
        with ThreadPoolExecutor(max_workers=4, thread_name_prefix="ADBInfo") as pool:
            futures = {
                "props": pool.submit(props_request),
                "network": pool.submit(network_request),
                "version": pool.submit(version_request),
                "listener": pool.submit(listener_request),
            }
            for key, future in futures.items():
                try:
                    value = future.result()
                except (ADBError, OSError, ValueError):
                    value = {"props": {k: "未知" for k in props}, "network": [], "version": (None, "unknown"), "listener": ""}[key]
                if key == "props":
                    values.update(value)
                elif key == "network":
                    values["network_addresses"] = value
                    values["ips"] = [
                        entry["ip"] for entry in value if entry["role"] != "蜂窝/隧道"
                    ]
                    values["suggested_ip"] = values["ips"][0] if values["ips"] else ""
                elif key == "version":
                    values["installed_version"], values["install_state"] = value
                elif key == "listener":
                    values["listening_address"] = value
        values["install_status"] = {"installed": "已安装", "absent": "未安装", "unknown": "状态未知"}[values["install_state"]]
        return values

    def packages(self, serial: str, system: bool = False) -> list[str]:
        mode = "-s" if system else "-3"
        output = self.shell(serial, "pm", "list", "packages", mode, timeout=25)
        return sorted({
            line.strip().removeprefix("package:")
            for line in output.splitlines()
            if line.strip().startswith("package:") and PKG_RE.fullmatch(line.strip().removeprefix("package:"))
        })

    def disabled_packages(self, serial: str) -> set[str]:
        output = self.shell(serial, "pm", "list", "packages", "-d", timeout=25)
        return {
            line.strip().removeprefix("package:")
            for line in output.splitlines()
            if line.strip().startswith("package:")
        }

    def remove_user_app(self, serial: str, package: str) -> str:
        if not PKG_RE.fullmatch(package):
            raise ValueError("应用包名不合法")
        if package not in self.packages(serial, system=False):
            raise ValueError("仅允许卸载用户安装的应用")
        result = self.shell(serial, "pm", "uninstall", "--user", "0", package, timeout=40)
        if "Success" not in result:
            raise ADBError(result)
        return result

    def toggle_system_app(self, serial: str, package: str, enabled: bool) -> str:
        if not PKG_RE.fullmatch(package):
            raise ValueError("应用包名不合法")
        if package in CRITICAL_EXACT or package.startswith(CRITICAL_PREFIXES):
            raise ValueError("已阻止对系统关键组件的操作")
        if package not in self.packages(serial, system=True):
            raise ValueError("不是当前系统组件")
        args = ("enable", "--user", "0", package) if enabled else ("disable-user", "--user", "0", package)
        return self.shell(serial, "pm", *args, timeout=35)

    def restart(self, serial: str) -> None:
        self.selected(serial, "reboot", timeout=12)

    def poweroff(self, serial: str) -> None:
        self.shell(serial, "reboot", "-p", timeout=12)
