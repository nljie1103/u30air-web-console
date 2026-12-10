"""Focused safety and integration tests for the desktop bridge."""
import os
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

DIR = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(DIR))
from bridge import DesktopBridge
from version import APP_VERSION


class TestDesktopBridge(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.env = patch.dict(os.environ, {"LOCALAPPDATA": self.temp.name})
        self.env.start()
        self.addCleanup(self.env.stop)
        self.bridge = DesktopBridge()

    def test_version_and_config(self):
        env = self.bridge.environment()
        # The single version constant, not a literal that must be edited per release.
        self.assertEqual(env["version"], APP_VERSION)
        self.assertIn("adb_found", env)
        self.assertTrue(Path(self.bridge.settings_file).parent.is_dir())

    def test_private_ip_validation(self):
        for valid in ("192.168.1.1", "10.20.0.3", "172.20.1.1"):
            self.assertEqual(DesktopBridge._validate_ip(valid), valid)
        for invalid in ("8.8.8.8", "127.0.0.1", "169.254.2.3", "0.0.0.0",
                        "192.168.1.1;shutdown", "example.com"):
            with self.subTest(invalid=invalid):
                with self.assertRaises((ValueError, TypeError)):
                    DesktopBridge._validate_ip(invalid)

    def test_saved_device_ip_persists_only_for_active_interface(self):
        self.bridge._remember_device_ip("serial-A", "192.168.0.1")
        self.assertEqual(
            self.bridge._load_settings()["device_web_ips"]["serial-A"],
            "192.168.0.1",
        )
        class FakeDevice:
            def __init__(self):
                self.ips = ["192.168.0.1", "10.10.14.1"]
            def device_info(self, serial):
                return {"ips": self.ips, "model": "U30 Air"}
        device = FakeDevice()
        with patch.object(self.bridge, "_ready", return_value=device):
            data = self.bridge.device_info("serial-A")
            self.assertEqual(data["preferred_ip"], "192.168.0.1")
            self.assertTrue(data["has_saved_ip"])
            device.ips = ["10.10.14.1"]
            data = self.bridge.device_info("serial-A")
            self.assertEqual(data["preferred_ip"], "10.10.14.1")
            self.assertFalse(data["has_saved_ip"])

    def test_missing_adb_fails_safely(self):
        self.bridge.adb_path = None
        with self.assertRaisesRegex(ValueError, "ADB"):
            self.bridge.list_devices()

    def test_operation_failure_recorded_and_lock_released(self):
        with self.assertRaisesRegex(RuntimeError, "simulated"):
            self.bridge._execute("模拟操作", lambda: (_ for _ in ()).throw(RuntimeError("simulated")))
        entries = self.bridge.get_logs()
        self.assertEqual(entries[-1]["level"], "error")
        self.assertIn("模拟操作", entries[-1]["message"])
        self.assertEqual(self.bridge._execute("第二次", lambda: 42), 42)

    def test_log_clear_does_not_reappear_on_poll(self):
        self.bridge.log("hello")
        self.assertEqual(len(self.bridge.get_logs()), 1)
        self.assertTrue(self.bridge.clear_logs())
        self.assertEqual(self.bridge.get_logs(), [])

    def test_user_approval_required_by_frontend_not_backend(self):
        # Bridge does not offer arbitrary command execution or generic shell APIs.
        for name in ("run_shell", "exec_command", "root", "adb_shell"):
            self.assertFalse(hasattr(self.bridge, name))

    def test_boot_toggle_uses_fixed_device_command_and_boolean(self):
        from unittest.mock import Mock
        from adb_client import DATA_DIR
        device=Mock()
        device.shell.return_value='{"enabled":true,"prepared":true,"restored":false}'
        with patch.object(self.bridge,"_ready",return_value=device):
            self.assertTrue(self.bridge.read_boot("A")["enabled"])
            self.assertTrue(self.bridge.configure_boot("A",True)["enabled"])
            device.shell.assert_called_with("A",DATA_DIR+"/current","-boot-action","enable",timeout=100)
            with self.assertRaises(ValueError):
                self.bridge.configure_boot("A","false")
            device.shell.return_value='{"enabled":false,"prepared":true}'
            self.assertFalse(self.bridge.configure_boot("B",False)["enabled"])
            device.shell.assert_called_with("B",DATA_DIR+"/current","-boot-action","disable",timeout=100)
            self.bridge.configure_boot("B",True,"magisk")
            device.shell.assert_called_with("B",DATA_DIR+"/current","-boot-action","enable",timeout=100)
            self.bridge.configure_boot("B",False,"magisk-remove")
            device.shell.assert_called_with("B",DATA_DIR+"/current","-boot-action","magisk-remove",timeout=100)
            with self.assertRaises(ValueError):
                self.bridge.configure_boot("B",True,"arbitrary-command")
            device.shell.return_value='{"enabled":"true","prepared":false}'
            with self.assertRaises(ValueError):
                self.bridge.read_boot("A")

    def test_two_manager_instances_merge_settings_without_lost_updates(self):
        first=self.bridge
        second=DesktopBridge()
        first._remember_device_ip("A","192.168.1.1")
        second._remember_device_ip("B","192.168.2.1")
        chosen=Path(self.temp.name)/"adb.exe"
        chosen.touch()
        first._commit_adb_path(chosen)
        second._remember_device_ip("C","192.168.3.1")
        saved=first._load_settings()
        self.assertEqual(saved["adb_path"],str(chosen))
        self.assertEqual(set(saved["device_web_ips"]),{"A","B","C"})

    def test_save_failure_does_not_change_active_adb(self):
        path=Path(self.temp.name)/"adb.exe"
        path.touch()
        self.bridge._commit_adb_path(path)
        new=path.parent/"next"/"adb.exe"
        new.parent.mkdir()
        new.touch()
        with patch.object(self.bridge,"_save_settings",side_effect=PermissionError("locked")):
            with self.assertRaises(PermissionError):
                self.bridge._commit_adb_path(new)
        self.assertEqual(self.bridge.adb_path,path)
        self.assertEqual(self.bridge._load_settings()["adb_path"],str(path))

    def test_open_web_revalidates_target(self):
        from adb_client import ADBError
        with patch.object(self.bridge,"_ready"), patch("bridge.read_running_listener",return_value="192.168.0.1:9000") as ready, patch("bridge.webbrowser.open") as browser:
            with self.assertRaises(ADBError):
                self.bridge.open_web("serial-A","192.168.0.1",8765)
            browser.assert_not_called()
            self.assertEqual(self.bridge.open_web("serial-A","192.168.0.1",9000),"http://192.168.0.1:9000")
            self.assertEqual(ready.call_args.args[1],"serial-A")
            browser.assert_called_once_with("http://192.168.0.1:9000")

    def test_udp_rpc_validates_and_binds_serial(self):
        from unittest.mock import Mock
        from adb_client import DATA_DIR
        device=Mock()
        device.shell.return_value='{"supported":true,"installed":true,"targets":[]}'
        with patch.object(self.bridge,"_ready",return_value=device):
            self.assertTrue(self.bridge.read_udp("A")["supported"])
            device.shell.assert_called_with("A",DATA_DIR+"/current","-udp-action","status",timeout=100)
            with self.assertRaises(ValueError):
                self.bridge.configure_udp("A","add","02:11:22:33:44:55; id")
            with self.assertRaises(ValueError):
                self.bridge.configure_udp("A","shell")
            device.shell.reset_mock()
            self.bridge.configure_udp("B","add","02:11:22:33:44:55","name; 'quoted'")
            args=device.shell.call_args.args
            self.assertEqual(args[:4],("B",DATA_DIR+"/current","-udp-action","add"))
            self.assertEqual(args[4:6],("-udp-mac","02:11:22:33:44:55"))
            import shlex
            self.assertEqual(shlex.split(args[-1]),["name; 'quoted'"])

    def test_app_metadata_validated_and_bound_to_device(self):
        from unittest.mock import Mock
        from adb_client import DATA_DIR
        import json
        adb=Mock()
        adb.shell.return_value=json.dumps({"package":"com.example.app","label":"Example","icon":None})
        with patch.object(self.bridge,"_ready",return_value=adb), patch("bridge.Path.is_file",return_value=False):
            result=self.bridge.app_metadata("serial-A","com.example.app")
            self.assertEqual(result,{"name":"com.example.app","label":"Example","icon":""})
            adb.shell.assert_called_with("serial-A",DATA_DIR+"/current","-app-metadata","com.example.app",timeout=18)
            adb.shell.reset_mock()
            with self.assertRaises(ValueError): self.bridge.app_metadata("serial-A","com.example.app;id")
            adb.shell.assert_not_called()


if __name__ == "__main__":
    unittest.main()
