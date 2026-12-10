"""Release download, integrity validation and on-device installation."""
from __future__ import annotations

from dataclasses import dataclass
import hashlib
import ipaddress
import json
from pathlib import Path
import re
import tempfile
import time
from urllib.error import URLError
from urllib.request import build_opener, ProxyHandler
from urllib.request import Request, urlopen
from zipfile import ZipFile
import io
import os

from adb_client import ADB, ADBError, DATA_DIR, is_rfc1918, managed_adb_candidates, ADB_DISTRIBUTION
from device_job import run_device_job
from process_lock import process_lock
import release_signing


REPOSITORY = "nljie1103/u30air-web-console"
RELEASE_API = f"https://api.github.com/repos/{REPOSITORY}/releases/latest"
PACKAGE_NAME = "android-web-desktop-arm64.zip"
ASSET_LIMIT = 35 * 1024 * 1024
BINARY_LIMIT = 24 * 1024 * 1024
VERSION_PATTERN = re.compile(r"^\d+\.\d+\.\d+$")
INSTALL_FILES = {
    "desktopd": "desktopd",
    "installer/start.sh": "start.sh",
    "installer/stop.sh": "stop.sh",
}


@dataclass(frozen=True)
class Package:
    version: str
    files: dict[str, bytes]


DOWNLOAD_PREFIX = f"https://github.com/{REPOSITORY}/releases/download/"


def parse_release(data: dict) -> dict:
    version_tag = data.get("tag_name", "")
    if not re.fullmatch(r"v\d+\.\d+\.\d+", version_tag):
        raise ValueError("GitHub Release 版本号格式不正确")
    assets = {a.get("name"): a for a in data.get("assets", []) if isinstance(a, dict)}
    package = assets.get(PACKAGE_NAME)
    if package is None:
        raise ValueError("Release 缺少 Android ARM64 安装 ZIP")
    url = package.get("browser_download_url", "")
    if not url.startswith(DOWNLOAD_PREFIX):
        raise ValueError("Release 下载地址不可信")
    digest = package.get("digest", "")
    if not re.fullmatch(r"sha256:[a-fA-F0-9]{64}", digest):
        raise ValueError("Release 没有提供可验证的 SHA256 摘要")
    signature_url = (assets.get(PACKAGE_NAME + ".sig") or {}).get("browser_download_url", "")
    if signature_url and not signature_url.startswith(DOWNLOAD_PREFIX):
        raise ValueError("Release 签名地址不可信")
    return {
        "version": version_tag[1:],
        "notes": data.get("body") or "",
        "url": url,
        "sha256": digest[7:].lower(),
        "signature_url": signature_url,
    }


def fetch_release() -> dict:
    req = Request(RELEASE_API, headers={"Accept": "application/vnd.github+json", "User-Agent": "Android-Web-Desktop-Manager"})
    with urlopen(req, timeout=25) as r:
        body = r.read(1_000_001)
    if len(body) > 1_000_000:
        raise ValueError("Release 元数据过大")
    return parse_release(json.loads(body))


def download_release(release: dict, progress=lambda _: None) -> bytes:
    req = Request(release["url"], headers={"User-Agent": "Android-Web-Desktop-Manager"})
    parts: list[bytes] = []
    size = 0
    with urlopen(req, timeout=75) as r:
        while True:
            chunk = r.read(256 * 1024)
            if not chunk:
                break
            size += len(chunk)
            if size > ASSET_LIMIT:
                raise ValueError("安装包超过限制大小")
            parts.append(chunk)
            progress(f"下载中：{size // 1024} KB")
    content = b"".join(parts)
    actual = hashlib.sha256(content).hexdigest()
    if actual != release["sha256"]:
        raise ValueError("安装包 SHA256 校验失败，已停止安装")
    keys = release_signing.trusted_keys()
    if keys:
        # Once a signing key is published, a release without a valid
        # signature is refused even if GitHub reports a matching digest.
        if not release.get("signature_url"):
            raise ValueError("该版本没有发布签名文件，已停止安装")
        with urlopen(Request(release["signature_url"], headers={"User-Agent": "Android-Web-Desktop-Manager"}), timeout=30) as r:
            signature = r.read(1025)
        if len(signature) > 1024:
            raise ValueError("签名文件过大")
        release_signing.verify_release(content, signature.decode("ascii", "replace"), keys)
        progress("安装包签名验证通过")
    return content


def parse_package(content: bytes) -> Package:
    if len(content) > ASSET_LIMIT:
        raise ValueError("安装包过大")
    files = {}
    with ZipFile(io.BytesIO(content)) as archive:
        names = set(archive.namelist())
        required = {"VERSION", *INSTALL_FILES.keys()}
        if not required.issubset(names):
            raise ValueError("不是有效的 Android Web Desktop 安装包")
        if archive.getinfo("VERSION").file_size > 128:
            raise ValueError("版本信息过大")
        version = archive.read("VERSION").decode("ascii").strip()
        if not VERSION_PATTERN.fullmatch(version):
            raise ValueError("安装包版本号不合法")
        for path, name in INSTALL_FILES.items():
            info = archive.getinfo(path)
            limit = BINARY_LIMIT if name == "desktopd" else 50_000
            if info.file_size > limit:
                raise ValueError(f"安装文件超限：{name}")
            data = archive.read(path)
            if not data:
                raise ValueError(f"安装文件为空：{name}")
            files[name] = data
    binary = files["desktopd"]
    if len(binary) < 20 or binary[:4] != b"\x7fELF" or binary[4] != 2 or int.from_bytes(binary[18:20], "little") != 183:
        raise ValueError("安装包不是 Android ARM64 ELF 程序")
    return Package(version, files)



def verify_remote_service(adb: ADB, serial: str, version: str, progress=lambda _: None) -> None:
    """Verify the Android service through a local ADB-forwarded health endpoint.

    Unlike reading a password or symlink, this proves the expected version has
    actually started and has bound its LAN HTTP listener.
    """
    last_error: Exception | None = None
    opener = build_opener(ProxyHandler({}))
    for attempt in range(14):
        forward_port: str | None = None
        try:
            health_port = adb.shell(serial, "cat", DATA_DIR + "/health.port", timeout=6).strip()
            if not re.fullmatch(r"[0-9]{1,5}", health_port) or not (1 <= int(health_port) <= 65535):
                raise ADBError("设备健康检查端口无效")
            forward_port = adb.selected(
                serial, "forward", "tcp:0", "tcp:" + health_port, timeout=6
            ).strip()
            if not re.fullmatch(r"[0-9]{1,5}", forward_port) or not (1 <= int(forward_port) <= 65535):
                raise ADBError("ADB forward 没有返回有效的本地端口")
            with opener.open("http://127.0.0.1:" + forward_port + "/healthz", timeout=1.5) as response:
                if response.status != 200:
                    raise ADBError("健康检查 HTTP 状态码异常")
                data = json.loads(response.read(2048))
            if data.get("status") == "ok" and data.get("version") == version and data.get("ready") is True:
                progress("服务健康检查通过，网页端口已监听")
                return
            if data.get("version") != version:
                raise ADBError("启动的服务版本与安装包不一致")
            raise ADBError("Android 网页服务尚未监听局域网端口")
        except (ADBError, OSError, ValueError, URLError, json.JSONDecodeError) as exc:
            last_error = exc
            if attempt in (0, 4, 9):
                progress("等待 Android 网页服务就绪…")
            if attempt != 13:
                time.sleep(0.5)
        finally:
            if forward_port:
                try:
                    adb.selected(serial, "forward", "--remove", "tcp:" + forward_port, timeout=6)
                except ADBError:
                    pass
    raise ADBError("部署后健康检查未通过：" + str(last_error or "无响应"))

def remote_entries(adb: ADB, serial: str) -> set[str]:
    # Listing failure is not evidence of absence; never treat transport or
    # permission errors as a missing file.
    return set(adb.shell(serial, "ls", "-a", DATA_DIR, timeout=8).splitlines())


def install_on_device(
    adb: ADB, serial: str, package: Package, ip: str, port: int = 8765,
    progress=lambda _: None,
    auth_enabled: bool | None = None, auth_password: str = "",
    auth_change_confirmed: bool = False,
    preserve_port: bool = False,
) -> tuple[str, str]:
    if not isinstance(auth_change_confirmed, bool):
        raise ValueError("认证变更确认格式错误")
    if auth_enabled is not None:
        if not isinstance(auth_enabled, bool):
            raise ValueError("登录开关必须为布尔值")
        if auth_enabled and not auth_password:
            raise ValueError("开启网页密码时需要设置密码（不要求复杂度或最短长度）")
        if not isinstance(auth_password, str):
            raise ValueError("密码格式错误")
    parsed = ipaddress.ip_address(ip)
    if (parsed.version != 4 or not is_rfc1918(str(parsed))):
        raise ValueError("访问 IP 必须是设备的私有局域网地址")
    if type(port) is not int or not 1024 <= port <= 65535:
        raise ValueError("不支持该网页端口")
    if adb.getprop(serial, "ro.product.cpu.abi") != "arm64-v8a":
        raise ADBError("设备不是 arm64-v8a，无法安装此程序")
    # Do not replace an already-running instance with a listener bound to
    # a stale carrier/USB IP. Check before stopping the previous version.
    try:
        from adb_client import parse_network_addresses
        interfaces = parse_network_addresses(
            adb.shell(serial, "ip", "-o", "-4", "addr", "show", timeout=9)
        )
    except (ADBError, OSError, ValueError) as exc:
        raise ADBError("无法确认设备网络接口，请刷新后重试；未修改设备") from exc
    if not interfaces:
        raise ADBError("未能读取有效设备网络接口，已取消部署")
    if ip not in {entry["ip"] for entry in interfaces}:
        raise ADBError(
            f"设备当前没有配置 {ip}。请确认网关地址属于该设备的网络接口后再部署。"
        )
    if any(entry["ip"] == ip and entry["role"] == "蜂窝/隧道" for entry in interfaces):
        raise ADBError(
            f"{ip} 属于蜂窝数据或隧道接口，不适合当作固定网页管理地址；"
            "请改用设备的 Wi-Fi 热点网关地址。"
        )

    request = {
        "operation": "deploy", "version": package.version, "address": f"{ip}:{port}",
        "auth_enabled": auth_enabled, "auth_password": auth_password,
        "auth_change_confirmed": auth_change_confirmed, "replace": True, "preserve_port": preserve_port,
    }
    result = run_device_job(adb, serial, request, package.files, progress)
    address = result.get("address", "")
    host, sep, actual_port = address.partition(":")
    if host != ip or not sep or not actual_port.isascii() or not actual_port.isdecimal() or not 1024 <= int(actual_port) <= 65535:
        raise ADBError("部署已提交，但设备返回的监听地址无效，请刷新状态")
    # The device-side job has already verified the exact service instance.
    # A preserved legacy password need not be returned to the host.
    password = auth_password if auth_enabled is True else ""
    return "http://" + address, password


def uninstall_from_device(adb: ADB, serial: str) -> str:
    run_device_job(adb, serial, {"operation": "uninstall"})
    return "本机网页桌面及其配置数据已卸载"


def official_adb_download(progress=lambda _: None) -> Path:
    """One-click download from Google's HTTPS source; no PATH/admin changes.

    Extract into a temporary directory and replace the working ADB files
    only after validating that all required Windows PE files are present.
    """
    import os
    url = "https://dl.google.com/android/repository/platform-tools-latest-windows.zip"
    target = Path(os.environ.get("LOCALAPPDATA", str(Path.home()))) / "AndroidWebDesktop" / "platform-tools"
    target.parent.mkdir(parents=True, exist_ok=True)
    req = Request(url, headers={"User-Agent": "Android-Web-Desktop-Manager"})
    chunks = []
    total = 0
    progress("连接 Google 官方 Platform Tools 下载地址…")
    with urlopen(req, timeout=70) as r:
        while True:
            block = r.read(512 * 1024)
            if not block:
                break
            total += len(block)
            if total > 100 * 1024 * 1024:
                raise ValueError("官方工具包超过下载大小限制")
            chunks.append(block)
            progress(f"正在下载官方 ADB：{total // 1024} KB")
    try:
        archive = ZipFile(io.BytesIO(b"".join(chunks)))
    except Exception as exc:
        raise ValueError("下载到的 Google ADB ZIP 格式错误") from exc
    required = ADB_DISTRIBUTION
    with tempfile.TemporaryDirectory(prefix="awd-adb-", dir=target.parent) as temporary:
        stage = Path(temporary)
        for name in required:
            info = archive.getinfo("platform-tools/" + name)
            if info.file_size < 400 or info.file_size > 40 * 1024 * 1024:
                raise ValueError(f"Google Platform Tools 文件大小异常：{name}")
            data = archive.read("platform-tools/" + name)
            if data[:2] != b"MZ":
                raise ValueError(f"Platform Tools Windows 文件头签名异常：{name}")
            (stage / name).write_bytes(data)
        # Transfer and validation are private; serialize only publication.
        # A second process must recheck the complete group after acquiring
        # the lock, not rely on its earlier filesystem snapshot.
        with process_lock(target.parent / ".adb-publish.lock"):
            for executable in managed_adb_candidates(target.parent):
                folder = executable.parent
                if all((folder / name).read_bytes() == (stage / name).read_bytes() for name in required):
                    progress("Google 官方 ADB 已是当前下载版本")
                    return executable
            if target.exists():
                digest = hashlib.sha256()
                for name in required:
                    digest.update(hashlib.sha256((stage / name).read_bytes()).digest())
                target = target.parent / ("platform-tools-" + digest.hexdigest()[:32])
                if target.exists():
                    raise ADBError("同摘要 ADB 目录异常，原文件已保留，请检查本地文件")
            os.replace(stage, target)
    progress("Google 官方 ADB 已安装，无需配置环境变量")
    return target / "adb.exe"


def read_device_auth(adb: ADB, serial: str, entries=None) -> dict:
    """Return the login toggle only; only a confirmed absent file is legacy."""
    if entries is None:
        entries = remote_entries(adb, serial)
    if "auth.json" not in entries:
        return {"enabled": True, "configured": False}
    raw = adb.shell(serial, "cat", DATA_DIR + "/auth.json", timeout=7)
    try:
        value = json.loads(raw)
        if not isinstance(value["enabled"], bool) or not isinstance(value.get("password", ""), str):
            raise ValueError("invalid config")
        if value["enabled"] and not value.get("password"):
            raise ValueError("empty password")
    except (ValueError, TypeError, KeyError) as exc:
        raise ADBError("设备认证配置无法读取，已停止操作") from exc
    return {"enabled": value["enabled"], "configured": True}


def configure_device_auth(adb: ADB, serial: str, enabled: bool, password: str = "",
                          progress=lambda _: None) -> dict:
    if not isinstance(enabled, bool) or not isinstance(password, str):
        raise ValueError("登录设置格式错误")
    run_device_job(adb, serial, {
        "operation": "auth", "auth_enabled": enabled, "auth_password": password,
        "auth_change_confirmed": True,
    }, progress=progress)
    return {"enabled": enabled, "message": "网页登录设置已应用"}
