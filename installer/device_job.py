"""Submit isolated jobs to the shared, device-owned maintenance transaction."""
from __future__ import annotations

import json
from pathlib import Path
import sys
import tempfile
import uuid

from adb_client import ADBError, DATA_DIR


def maintenance_tool() -> Path:
    if getattr(sys, "frozen", False):
        path = Path(sys._MEIPASS) / "awd-maintenance"
    else:
        path = Path(__file__).resolve().parent / "build" / "awd-maintenance"
    if not path.is_file():
        raise ADBError("缺少设备维护组件，请使用完整客户端或先构建维护组件")
    return path


def run_device_job(adb, serial: str, request: dict, files=None, progress=lambda _: None) -> dict:
    """All uploads are private. Only the detached Go job mutates shared state.

    Once submission starts, an uncertain transport result must never cause the
    host to delete a potentially running job. The device owns recovery.
    """
    tool = maintenance_tool()
    stage = DATA_DIR.rsplit("/", 1)[0] + "/.awd-job-" + uuid.uuid4().hex
    created = submitted = terminal = False
    try:
        adb.shell(serial, "mkdir", "-m", "700", stage, timeout=15)
        created = True
        with tempfile.TemporaryDirectory(prefix="awd-job-") as tmp:
            local = Path(tmp)
            spec = local / "request.json"
            spec.write_text(json.dumps(request, ensure_ascii=False), encoding="utf-8")
            adb.selected(serial, "push", str(tool), stage + "/awd-maintenance", timeout=60)
            for name, data in (files or {}).items():
                if name not in {"desktopd", "start.sh", "stop.sh", "payload.apk"}:
                    raise ValueError("未知维护组件")
                path = local / name
                if isinstance(data, Path):
                    path = data
                else:
                    path.write_bytes(data)
                progress("暂存 " + name)
                adb.selected(serial, "push", str(path), stage + "/" + name, timeout=180)
            adb.selected(serial, "push", str(spec), stage + "/request.json", timeout=20)
        adb.shell(serial, "chmod", "700", stage + "/awd-maintenance")
        adb.shell(serial, "chmod", "600", stage + "/request.json")
        progress("提交设备端维护事务")
        submitted = True  # A lost submit response does not prove no worker started.
        try:
            adb.shell(serial, stage + "/awd-maintenance", "-submit-job", stage, "-state-dir", DATA_DIR, timeout=15)
        except ADBError as exc:
            raise ADBError("提交结果未确认，请勿重复操作。任务：" + stage) from exc
        try:
            adb.shell(serial, stage + "/awd-maintenance", "-wait-job", stage, "-state-dir", DATA_DIR, timeout=230)
        except ADBError:
            pass  # Read the authoritative terminal record, not the transport status.
        try:
            raw = adb.shell(serial, "cat", stage + "/result.json", timeout=10)
            result = json.loads(raw)
            if not isinstance(result, dict) or not isinstance(result.get("ok"), bool):
                raise ValueError("invalid terminal record")
        except (ADBError, OSError, ValueError) as exc:
            raise ADBError("设备端事务结果尚未确认，可能仍在执行；请勿重复部署。任务：" + stage) from exc
        terminal = True
        if not result["ok"]:
            raise ADBError(str(result.get("error") or "设备端维护失败"))
        progress("设备端事务验收通过")
        return result
    finally:
        if created and (not submitted or terminal):
            try:
                adb.shell(serial, "rm", "-rf", stage, timeout=15)
            except ADBError:
                pass
