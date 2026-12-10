"""Ed25519 release-signature verification without third-party packages.

The Windows manager checks the same detached signature and the same trusted
keys (web-console/release-signing.pub) as the on-device updater. Verification
follows the RFC 8032 reference algorithm; it only runs once per download, so
plain integer arithmetic is fast enough.
"""
from __future__ import annotations

import base64
import binascii
import hashlib
import sys
from pathlib import Path

_P = 2**255 - 19
_Q = 2**252 + 27742317777372353535851937790883648493
_D = -121665 * pow(121666, _P - 2, _P) % _P
_SQRT_M1 = pow(2, (_P - 1) // 4, _P)


def _inv(x: int) -> int:
    return pow(x, _P - 2, _P)


def _recover_x(y: int, sign: int) -> int | None:
    if y >= _P:
        return None
    x2 = (y * y - 1) * _inv(_D * y * y + 1)
    if x2 == 0:
        return None if sign else 0
    x = pow(x2, (_P + 3) // 8, _P)
    if (x * x - x2) % _P:
        x = x * _SQRT_M1 % _P
    if (x * x - x2) % _P:
        return None
    if (x & 1) != sign:
        x = _P - x
    return x


def _add(a: tuple, b: tuple) -> tuple:
    x1, y1, z1, t1 = a
    x2, y2, z2, t2 = b
    aa = (y1 - x1) * (y2 - x2) % _P
    bb = (y1 + x1) * (y2 + x2) % _P
    cc = 2 * t1 * t2 * _D % _P
    dd = 2 * z1 * z2 % _P
    e, f, g, h = bb - aa, dd - cc, dd + cc, bb + aa
    return (e * f % _P, g * h % _P, f * g % _P, e * h % _P)


def _mul(s: int, point: tuple) -> tuple:
    result = (0, 1, 1, 0)
    while s:
        if s & 1:
            result = _add(result, point)
        point = _add(point, point)
        s >>= 1
    return result


def _equal(a: tuple, b: tuple) -> bool:
    return (a[0] * b[2] - b[0] * a[2]) % _P == 0 and (a[1] * b[2] - b[1] * a[2]) % _P == 0


def _decompress(data: bytes) -> tuple | None:
    y = int.from_bytes(data, "little")
    sign = y >> 255
    y &= (1 << 255) - 1
    x = _recover_x(y, sign)
    return None if x is None else (x, y, 1, x * y % _P)


_GY = 4 * _inv(5) % _P
_GX = _recover_x(_GY, 0)
_G = (_GX, _GY, 1, _GX * _GY % _P)


def verify(public_key: bytes, message: bytes, signature: bytes) -> bool:
    """Return True only for a valid Ed25519 signature of message."""
    if len(public_key) != 32 or len(signature) != 64:
        return False
    a = _decompress(public_key)
    r = _decompress(signature[:32])
    s = int.from_bytes(signature[32:], "little")
    if a is None or r is None or s >= _Q:
        return False
    digest = hashlib.sha512()
    for part in (signature[:32], public_key, message):
        digest.update(part)
    h = int.from_bytes(digest.digest(), "little") % _Q
    return _equal(_mul(s, _G), _add(r, _mul(h, a)))


def parse_keys(text: str) -> list[bytes]:
    keys = []
    for line in text.splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        try:
            raw = base64.b64decode(line, validate=True)
        except (binascii.Error, ValueError):
            continue
        if len(raw) == 32:
            keys.append(raw)
    return keys


def trusted_keys() -> list[bytes]:
    """Keys bundled with the manager; the same file the device binary embeds."""
    if getattr(sys, "frozen", False):
        path = Path(sys._MEIPASS) / "release-signing.pub"  # type: ignore[attr-defined]
    else:
        path = Path(__file__).resolve().parents[1] / "web-console" / "release-signing.pub"
    return parse_keys(path.read_text(encoding="utf-8"))


def verify_release(data: bytes, signature_text: str, keys: list[bytes]) -> None:
    """Raise ValueError unless signature_text is a valid signature by any key."""
    try:
        signature = base64.b64decode(signature_text.strip(), validate=True)
    except (binascii.Error, ValueError) as exc:
        raise ValueError("签名文件格式不正确") from exc
    if not any(verify(key, data, signature) for key in keys):
        raise ValueError("安装包签名无法通过可信公钥验证，已停止安装")
