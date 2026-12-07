"""Device-information performance regression tests (no actual ADB device required)."""
from pathlib import Path
import sys
import threading
import time
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from adb_client import ADB, ADBError


class SimulatedWirelessADB(ADB):
    def __init__(self, delay=0.10):
        self.delay = delay
        self.commands = []
        self.guard = threading.Lock()

    def shell(self, serial: str, *args: str, timeout: int = 20) -> str:
        with self.guard:
            self.commands.append((serial, args))
        time.sleep(self.delay)
        if args[0] == "getprop":
            return """[ro.product.manufacturer]: [Google]
[ro.product.brand]: [Google]
[ro.product.model]: [Pixel Mock]
[ro.build.version.release]: [16]
[ro.build.version.sdk]: [36]
[ro.product.cpu.abi]: [arm64-v8a]
[ro.build.display.id]: [MOCK-123]
[ro.serialno]: [ABC123]
"""
        if args[0] == "ip":
            return "2: wlan0 inet 192.168.0.1/24"
        if args[:2] == ("sh","-c") and "AWD_INSTALL_STATE" in args[2]:
            return "dir\n.\n..\ncurrent\n--AWD-END--\nexec\nreleases/3.0.2/desktopd"
        if args[1:3] == ("-service-action","ready"):
            return "192.168.0.1:8765"
        raise AssertionError(args)


class TestDeviceInfoPerformance(unittest.TestCase):
    def test_bulk_properties_and_parallel_requests(self):
        device = SimulatedWirelessADB()
        started = time.monotonic()
        result = device.device_info("USB-TEST")
        elapsed = time.monotonic() - started
        self.assertEqual(result["model"], "Pixel Mock")
        self.assertEqual(result["android"], "16")
        self.assertEqual(result["ips"], ["192.168.0.1"])
        self.assertEqual(result["installed_version"], "3.0.2")
        self.assertEqual(result["listening_address"], "192.168.0.1:8765")
        self.assertEqual(len(device.commands), 4, "device_info must not spawn per-property adb processes")
        # Listener identity is collected in a single remote snapshot.
        self.assertLess(elapsed, 0.5)

    def test_failure_of_one_component_preserves_other_details(self):
        device = SimulatedWirelessADB(delay=0)
        original_shell = device.shell

        def partial_failure(serial, *args, timeout=20):
            if args[0] == "ip":
                raise ADBError("network interface unavailable")
            return original_shell(serial, *args, timeout=timeout)

        device.shell = partial_failure
        data = device.device_info("USB-TEST")
        self.assertEqual(data["model"], "Pixel Mock")
        self.assertEqual(data["ips"], [])
        self.assertEqual(data["installed_version"], "3.0.2")

    def test_install_state_unknown_is_not_absent(self):
        device = SimulatedWirelessADB(delay=0)
        original = device.shell
        def unreadable(serial,*args,timeout=20):
            if args[:2] == ("sh","-c") and "AWD_INSTALL_STATE" in args[2]:
                raise ADBError("transport disconnected")
            return original(serial,*args,timeout=timeout)
        device.shell=unreadable
        self.assertEqual(device.device_info("USB-TEST")["install_state"],"unknown")

    def test_broken_current_and_recovery_marker_do_not_report_installed(self):
        device=SimulatedWirelessADB(delay=0)
        original=device.shell
        for response in ("dir\n.\n..\ncurrent\n--AWD-END--\nbroken\nreleases/3.0.2/desktopd","dir\n.\n..\ncurrent\ndeployment-recovery\n--AWD-END--\nexec\nreleases/3.0.2/desktopd"):
            def snapshot(serial,*args,timeout=20):
                if args[:2]==("sh","-c") and "AWD_INSTALL_STATE" in args[2]: return response
                return original(serial,*args,timeout=timeout)
            device.shell=snapshot
            self.assertEqual(device.device_info("USB-TEST")["install_state"],"unknown")

    def test_confirmed_absence_and_recovery_are_distinct(self):
        device=SimulatedWirelessADB(delay=0)
        original=device.shell
        for files,state in [(".\n..\nupdate.lock\nserver.lock","absent"),(".\n..\ndeployment-recovery","unknown"),(".\n..\ncurrent","unknown")]:
            def response(serial,*args,timeout=20):
                if args[:2] == ("sh","-c") and "AWD_INSTALL_STATE" in args[2]: return "dir\n"+files+"\n--AWD-END--\nnone"
                return original(serial,*args,timeout=timeout)
            device.shell=response
            with self.subTest(state=state):
                self.assertEqual(device.device_info("USB-TEST")["install_state"],state)

    def test_unready_or_wrong_interface_is_not_advertised(self):
        for mode in ("not_ready","wrong_address","network_error","old_version"):
            with self.subTest(mode=mode):
                device=SimulatedWirelessADB(delay=0)
                original=device.shell
                def response(serial,*args,timeout=20):
                    if args[1:3]==("-service-action","ready"):
                        if mode in ("not_ready","old_version"):
                            raise ADBError("service not ready or unsupported command")
                        if mode=="wrong_address":
                            return "192.168.2.1:8765"
                    if args[0]=="ip" and mode=="network_error":
                        raise ADBError("network unavailable")
                    return original(serial,*args,timeout=timeout)
                device.shell=response
                result=device.device_info("USB-TEST")
                self.assertEqual(result["listening_address"],"")
                self.assertEqual(result["install_state"],"installed")


if __name__ == "__main__":
    unittest.main()
