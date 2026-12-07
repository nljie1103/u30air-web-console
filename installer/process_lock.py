"""Cross-process advisory lock for per-user manager state.

Keep the lock inode permanently: unlinking an active lock creates two owners.
No third-party modules or administrator privileges are required.
"""
from contextlib import contextmanager
import os
import time
from pathlib import Path


@contextmanager
def process_lock(path: Path, timeout: float = 30):
    with path.open("a+b") as stream:
        # Windows locks a byte range, even when the file is initially empty.
        deadline = time.monotonic() + timeout
        while True:
            try:
                if os.name == "nt":
                    import msvcrt
                    stream.seek(0)
                    msvcrt.locking(stream.fileno(), msvcrt.LK_NBLCK, 1)
                else:
                    import fcntl
                    fcntl.flock(stream.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
                break
            except OSError as exc:
                if time.monotonic() >= deadline:
                    raise TimeoutError("其他客户端正在修改本地设置或 ADB，请重试") from exc
                time.sleep(0.05)
        try:
            yield
        finally:
            if os.name == "nt":
                stream.seek(0)
                msvcrt.locking(stream.fileno(), msvcrt.LK_UNLCK, 1)
            else:
                fcntl.flock(stream.fileno(), fcntl.LOCK_UN)
