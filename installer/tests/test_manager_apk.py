import sys
import tempfile
import unittest
from pathlib import Path
from zipfile import ZipFile
from unittest.mock import Mock, patch
import io

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import apk


class TestAPK(unittest.TestCase):
    def test_local_install(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "test.apk"
            with ZipFile(path, "w") as z:
                z.writestr("AndroidManifest.xml", b"manifest")
            adb = Mock()
            adb.getprop.return_value = "x86_64"
            adb.selected.return_value = "Success"
            self.assertEqual(apk.install_apk(adb, "device", str(path), False, lambda _: None), "Success")
            adb.selected.assert_called_once_with("device", "install", "-r", str(path), timeout=180)
            adb.selected.return_value = "Failure"
            with self.assertRaises(ValueError):
                apk.install_apk(adb, "device", str(path), False, lambda _: None)

    def test_download_and_cleanup(self):
        payload = io.BytesIO()
        with ZipFile(payload, "w") as z:
            z.writestr("AndroidManifest.xml", b"manifest")
        response = io.BytesIO(payload.getvalue())
        response.headers = {"Content-Length": str(len(payload.getvalue()))}
        adb = Mock()
        adb.getprop.return_value = "x86_64"
        paths = []
        def selected(serial, command, replace, path, timeout):
            self.assertTrue(Path(path).exists())
            self.assertEqual((serial, command, replace), ("device", "install", "-r"))
            paths.append(Path(path))
            return "Success"
        adb.selected.side_effect = selected
        with patch("apk.build_opener") as opener:
            opener.return_value.open.return_value = response
            apk.install_apk(adb, "device", "https://example.com/a.apk", True, lambda _: None)
        self.assertFalse(paths[0].exists())
        for invalid in ("http://example.com/a.apk", "https://user:pw@example.com/a.apk", "file:///tmp/a.apk"):
            with self.assertRaises(ValueError):
                apk.validate_url(invalid)


    def test_arm64_install_uses_shared_device_transaction(self):
        with tempfile.TemporaryDirectory() as tmp:
            path=Path(tmp)/"test.apk"
            with ZipFile(path,"w") as z:
                z.writestr("AndroidManifest.xml",b"manifest")
            adb=Mock()
            adb.getprop.return_value="arm64-v8a"
            with patch.object(apk,"run_device_job",return_value={"ok":True}) as job:
                self.assertEqual(apk.install_apk(adb,"A",str(path),False,lambda _:None),"Success")
            self.assertEqual(job.call_args.args[:4],(adb,"A",{"operation":"apk"},{"payload.apk":path}))
            adb.selected.assert_not_called()
