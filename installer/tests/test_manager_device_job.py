"""Host transport tests: isolated staging, authoritative results, and uncertain submission."""
import json
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from adb_client import ADBError, DATA_DIR
from device_job import run_device_job


class FakeTransport:
    def __init__(self, result=None, fail_submit=False, fail_wait=False):
        self.commands = []
        self.uploads = {}
        self.result = result
        self.fail_submit = fail_submit
        self.fail_wait = fail_wait

    def selected(self, serial, *args, timeout=20):
        self.commands.append((serial, *args))
        self.uploads[args[-1]] = Path(args[1]).read_bytes()
        return "ok"

    def shell(self, serial, *args, timeout=20):
        self.commands.append((serial, *args))
        if "-submit-job" in args and self.fail_submit:
            raise ADBError("lost transport")
        if "-wait-job" in args and self.fail_wait:
            raise ADBError("lost transport")
        if args[0] == "cat":
            if self.result is None:
                raise ADBError("no result")
            return json.dumps(self.result)
        return "ok"


class TestDeviceJobTransport(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        helper = Path(folder.name) / "helper"
        helper.write_bytes(b"test binary")
        patcher = patch("device_job.maintenance_tool", return_value=helper)
        patcher.start()
        self.addCleanup(patcher.stop)

    def test_private_uploads_and_authoritative_result(self):
        adb = FakeTransport({"ok": True,"address":"192.168.1.1:9000"}, fail_wait=True)
        result = run_device_job(adb,"serial-A",{"operation":"deploy","auth_password":"a b 中文"},{"desktopd":b"new"})
        self.assertEqual(result["address"],"192.168.1.1:9000")
        mkdir = adb.commands[0]
        stage = mkdir[-1]
        self.assertEqual(mkdir[:4],("serial-A","mkdir","-m","700"))
        self.assertTrue(stage.startswith(DATA_DIR.rsplit("/",1)[0]+"/.awd-job-"))
        self.assertTrue(all(p.startswith(stage+"/") for p in adb.uploads))
        self.assertEqual(json.loads(adb.uploads[stage+"/request.json"])["auth_password"],"a b 中文")
        self.assertEqual(adb.commands[-1],("serial-A","rm","-rf",stage))
        self.assertTrue(all(c[0]=="serial-A" for c in adb.commands))
        self.assertFalse(any("a b 中文" in " ".join(c) for c in adb.commands))

    def test_unknown_result_retains_staging(self):
        for fail_submit in (True,False):
            with self.subTest(fail_submit=fail_submit):
                adb = FakeTransport(fail_submit=fail_submit, fail_wait=True)
                with self.assertRaisesRegex(ADBError,"请勿重复"):
                    run_device_job(adb,"serial-A",{"operation":"auth"})
                self.assertFalse(any(c[1]=="rm" for c in adb.commands))

    def test_confirmed_failure_cleans_only_own_staging(self):
        adb = FakeTransport({"ok":False,"error":"service busy"})
        with self.assertRaisesRegex(ADBError,"service busy"):
            run_device_job(adb,"serial-A",{"operation":"uninstall"})
        self.assertEqual(adb.commands[-1],("serial-A","rm","-rf",adb.commands[0][-1]))
