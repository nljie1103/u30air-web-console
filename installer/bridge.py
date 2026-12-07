"""Desktop bridge between the Vue frontend and Android ADB operations.

The WebView exposes only these explicit methods, not a general shell.
"""
from __future__ import annotations

from collections import deque
from datetime import datetime
import json
import os
from pathlib import Path
import tempfile
import threading
from typing import Any
import webbrowser

from adb_client import ADB, ADBError, locate_adb, validate_lan_endpoint, read_running_listener
from process_lock import process_lock
from version import APP_VERSION
from apk import install_apk
from deployment import (
    download_release,
    fetch_release,
    install_on_device,
    parse_package,
    uninstall_from_device,
    official_adb_download, read_device_auth, configure_device_auth,
)


class DesktopBridge:
    def __init__(self):
        self._lock = threading.RLock()
        self._busy = threading.Lock()
        self._events: deque[dict[str, Any]] = deque(maxlen=300)
        base = Path(os.environ.get("LOCALAPPDATA", str(Path.home()))) / "AndroidWebDesktop"
        base.mkdir(parents=True, exist_ok=True)
        self.settings_file = base / "manager-settings.json"
        self.settings = self._load_settings()
        saved = self.settings.get("adb_path", "")
        self.adb_path = Path(saved) if saved and Path(saved).is_file() else locate_adb()
        self.version = APP_VERSION

    def _load_settings(self) -> dict:
        try:
            data = json.loads(self.settings_file.read_text(encoding="utf-8"))
            if not isinstance(data, dict):
                return {}
            if not isinstance(data.get("adb_path", ""), str):
                data.pop("adb_path", None)
            ips = data.get("device_web_ips", {})
            data["device_web_ips"] = {k: v for k, v in ips.items() if isinstance(k, str) and isinstance(v, str)} if isinstance(ips, dict) else {}
            return data
        except (OSError, ValueError):
            return {}

    def _save_settings(self) -> None:
        with self._lock:
            temp = None
            try:
                with tempfile.NamedTemporaryFile(mode="w", encoding="utf-8", dir=self.settings_file.parent,
                                                 prefix=".manager-settings-", delete=False) as stream:
                    temp = Path(stream.name)
                    json.dump(self.settings, stream, ensure_ascii=False, indent=2)
                    stream.flush()
                    os.fsync(stream.fileno())
                os.replace(temp, self.settings_file)
            finally:
                if temp is not None:
                    temp.unlink(missing_ok=True)

    def log(self, message: str, level: str = "info") -> None:
        now = datetime.now().strftime("%H:%M:%S")
        with self._lock:
            self._events.append({"time": now, "level": level, "message": message})

    def get_logs(self) -> list[dict]:
        with self._lock:
            return list(self._events)

    def clear_logs(self) -> bool:
        with self._lock:
            self._events.clear()
        return True

    def _adb(self) -> ADB:
        if not self.adb_path:
            raise ValueError("未检测到 ADB，请在设置页面选择或下载官方工具")
        return ADB(self.adb_path)

    def _ready(self, serial: str) -> ADB:
        adb = self._adb()
        if not any(d.serial == serial and d.state == "device" for d in adb.devices()):
            raise ValueError("目标设备未授权或已断开，请刷新设备列表")
        return adb

    def _execute(self, label: str, operation):
        if not self._busy.acquire(blocking=False):
            raise ValueError("已有设备操作在执行，请稍后再试")
        try:
            self.log(label)
            result = operation()
            self.log(label + " · 完成", "success")
            return result
        except Exception as exc:
            self.log(label + " · 失败：" + str(exc), "error")
            raise
        finally:
            self._busy.release()

    def environment(self) -> dict:
        return {
            "version": self.version,
            "adb_path": str(self.adb_path) if self.adb_path else "",
            "adb_found": bool(self.adb_path and self.adb_path.is_file()),
        }

    def list_devices(self) -> list[dict]:
        adb = self._adb()
        return [dict(serial=d.serial, state=d.state, detail=d.detail)
                for d in adb.devices()]

    def device_info(self, serial: str) -> dict:
        info = self._ready(serial).device_info(serial)
        # An address selected during a successful deployment belongs to that
        # device; never use a stale saved address if its interface disappeared.
        stored = self.settings.get("device_web_ips", {})
        saved = stored.get(serial, "") if isinstance(stored, dict) else ""
        available = info.get("ips", [])
        info["preferred_ip"] = saved if saved in available else (available[0] if available else "")
        info["has_saved_ip"] = saved in available and bool(saved)
        return info

    def _remember_device_ip(self, serial: str, ip: str) -> None:
        with self._lock:
            try:
                with process_lock(self.settings_file.parent / ".settings.lock"):
                    previous = self.settings
                    self.settings = self._load_settings()
                    stored = self.settings.get("device_web_ips", {}).copy()
                    stored[serial] = ip
                    self.settings["device_web_ips"] = stored
                    try:
                        self._save_settings()
                    except Exception:
                        self.settings = previous
                        raise
            except OSError as exc:
                self.log("设备操作成功，但本地 IP 偏好保存失败：" + str(exc), "error")

    def list_apps(self, serial: str, system: bool = False) -> list[dict]:
        adb = self._ready(serial)
        packages = adb.packages(serial, system=system)
        disabled = adb.disabled_packages(serial)
        return [{"name": name, "system": bool(system), "disabled": name in disabled}
                for name in packages]

    def connect(self, endpoint: str) -> str:
        valid = validate_lan_endpoint(endpoint)
        return self._execute("无线 ADB 连接 " + valid, lambda: self._adb().connect(valid))

    def set_adb_path(self, path: str) -> str:
        p = Path(path)
        if not p.is_file() or p.name.lower() != ("adb.exe" if os.name == "nt" else "adb"):
            raise ValueError("请选择有效的 adb 可执行文件")
        self._commit_adb_path(p)
        self.log("已设置 ADB 路径：" + str(p))
        return str(p)

    def _commit_adb_path(self, path: Path) -> None:
        with self._lock, process_lock(self.settings_file.parent / ".settings.lock"):
            previous = self.settings
            self.settings = self._load_settings()
            self.settings["adb_path"] = str(path)
            try:
                self._save_settings()
            except Exception:
                self.settings = previous
                raise
            self.adb_path = path

    def install_official_adb(self) -> str:
        def operation():
            path = official_adb_download(lambda msg: self.log(msg))
            self._commit_adb_path(path)
            return str(path)
        return self._execute("下载 Google 官方 Platform Tools", operation)

    def check_release(self) -> dict:
        return self._execute("检查最新版", fetch_release)

    @staticmethod
    def _validate_ip(ip: str) -> str:
        # App URLs must refer to a local device address, not an arbitrary URL.
        return validate_lan_endpoint(ip + ":5555").split(":")[0]

    def install_latest(self, serial: str, ip: str, auth_enabled: bool | None = None,
                       auth_password: str = "", auth_change_confirmed: bool = False) -> dict:
        def operation():
            adb = self._ready(serial)
            release = fetch_release()
            self.log(f"发现版本 v{release['version']}，下载并校验 SHA256")
            package = parse_package(download_release(release, lambda msg: self.log(msg)))
            if package.version != release["version"]:
                raise ValueError("安装包版本和 Release 不一致")
            url, password = install_on_device(
                adb, serial, package, self._validate_ip(ip), preserve_port=True,
                progress=lambda msg: self.log(msg),
                auth_enabled=auth_enabled, auth_password=auth_password,
                auth_change_confirmed=auth_change_confirmed,
            )
            self._remember_device_ip(serial, self._validate_ip(ip))
            return {"url": url, "password": password, "version": package.version, "auth_kept": auth_enabled is None}
        return self._execute("安装最新版 · " + serial, operation)

    def install_local(self, serial: str, ip: str, file_path: str,
                      auth_enabled: bool | None = None, auth_password: str = "",
                      auth_change_confirmed: bool = False) -> dict:
        def operation():
            adb = self._ready(serial)
            p = Path(file_path)
            if p.suffix.lower() != ".zip" or not p.is_file() or p.stat().st_size > 35 * 1024 * 1024:
                raise ValueError("本地安装包不存在或格式错误")
            package = parse_package(p.read_bytes())
            url, password = install_on_device(
                adb, serial, package, self._validate_ip(ip), preserve_port=True,
                progress=lambda msg: self.log(msg),
                auth_enabled=auth_enabled, auth_password=auth_password,
                auth_change_confirmed=auth_change_confirmed,
            )
            self._remember_device_ip(serial, self._validate_ip(ip))
            return {"url": url, "password": password, "version": package.version, "auth_kept": auth_enabled is None}
        return self._execute("安装本地版本 · " + serial, operation)

    def _boot_action(self, serial: str, action: str) -> dict:
        from adb_client import DATA_DIR
        result = json.loads(self._ready(serial).shell(serial, DATA_DIR + "/current", "-boot-action", action, timeout=20))
        if not isinstance(result, dict) or type(result.get("enabled")) is not bool or type(result.get("prepared")) is not bool:
            raise ValueError("设备自启状态无效")
        return result

    def read_boot(self, serial: str) -> dict:
        return self._boot_action(serial, "status")

    def configure_boot(self, serial: str, enabled: bool) -> dict:
        if type(enabled) is not bool:
            raise ValueError("自启配置格式错误")
        return self._execute("设置设备开机自启 · " + serial,
                             lambda: self._boot_action(serial, "enable" if enabled else "disable"))

    def setup_boot_helper(self, serial: str) -> str:
        import sys
        from device_job import run_device_job
        root = Path(sys._MEIPASS) if getattr(sys, "frozen", False) else Path(__file__).resolve().parents[1] / "web-console" / "boot-helper"
        apk = root / "awd-boot-helper.apk"
        if not apk.is_file():
            raise ValueError("当前客户端未包含签名的开机辅助 APK")
        def setup():
            self._boot_action(serial, "status")  # Reject old service versions before any upload.
            adb = self._ready(serial)
            run_device_job(adb, serial, {"operation":"apk"}, {"payload.apk":apk})
            adb.shell(serial,"am","start","-n","org.jiuliu.awd.boot/.SetupActivity",timeout=20)
            return "辅助组件已安装，请在 Android 屏幕上打开并完成本机 ADB 授权"
        return self._execute("安装开机辅助组件 · " + serial, setup)

    def read_auth(self, serial: str) -> dict:
        return read_device_auth(self._ready(serial), serial)

    def configure_auth(self, serial: str, enabled: bool, password: str = "") -> dict:
        return self._execute(
            "更新网页访问密码 · " + serial,
            lambda: configure_device_auth(
                self._ready(serial), serial, enabled, password,
                progress=lambda msg: self.log(msg),
            ),
        )

    def uninstall(self, serial: str) -> str:
        return self._execute("卸载网页桌面 · " + serial,
                             lambda: uninstall_from_device(self._ready(serial), serial))

    def install_application(self, serial: str, source: str, remote: bool) -> str:
        if not isinstance(remote, bool) or not isinstance(source, str):
            raise ValueError("APK 参数错误")
        return self._execute("安装 APK", lambda: install_apk(
            self._ready(serial), serial, source, remote, self.log))

    def uninstall_app(self, serial: str, package: str) -> str:
        return self._execute("卸载普通应用 · " + package,
                             lambda: self._ready(serial).remove_user_app(serial, package))

    def set_system_app(self, serial: str, package: str, enabled: bool) -> str:
        verb = "恢复" if enabled else "停用"
        return self._execute(verb + "系统组件 · " + package,
                             lambda: self._ready(serial).toggle_system_app(serial, package, enabled))

    def reboot(self, serial: str) -> str:
        def operation():
            self._ready(serial).restart(serial)
            return "已发送重启命令"
        return self._execute("重启设备 · " + serial, operation)

    def poweroff(self, serial: str) -> str:
        def operation():
            self._ready(serial).poweroff(serial)
            return "已发送关机命令"
        return self._execute("关闭设备 · " + serial, operation)

    def open_web(self, serial: str, ip: str, port: int = 8765) -> str:
        valid = self._validate_ip(ip)
        if type(port) is not int or not 1024 <= port <= 65535:
            raise ValueError("端口超出允许范围")
        endpoint = f"{valid}:{port}"
        if read_running_listener(self._ready(serial), serial) != endpoint:
            raise ADBError("服务监听地址已变化或尚未就绪，请刷新设备状态")
        url = "http://" + endpoint
        webbrowser.open(url)
        return url
