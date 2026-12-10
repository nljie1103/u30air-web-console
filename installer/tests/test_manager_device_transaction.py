"""Real Linux process regression tests for the same Go device-side implementation.

No physical device, system PM commands, or existing installation is touched.
The Go tests run on Linux CI; Windows runs the host/transport tests instead.
"""
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import tempfile
import time
import unittest
import uuid

ROOT = Path(__file__).resolve().parents[2]
SOURCE = ROOT / "web-console"
VERSION = json.loads((SOURCE / "version.json").read_text(encoding="utf-8"))["version"]


@unittest.skipUnless(os.name == "posix" and shutil.which("go") and Path("/proc/self/stat").is_file(), "requires Linux and Go")
class TestDeviceTransaction(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        import fcntl
        cls.fcntl = fcntl
        # AWD_TEST_LAN_IP names an already assigned private address when the
        # default route has none (containers, some developer machines).
        cls.ip = os.environ.get("AWD_TEST_LAN_IP", "")
        if not cls.ip:
            with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
                try:
                    s.connect(("192.0.2.1", 9))  # Route selection only; sends no packets.
                    cls.ip = s.getsockname()[0]
                except OSError:
                    cls.ip = socket.gethostbyname(socket.gethostname())
        if not any(ipaddress.ip_address(cls.ip) in ipaddress.ip_network(n) for n in ("10.0.0.0/8","172.16.0.0/12","192.168.0.0/16")):
            raise unittest.SkipTest("no assigned private IPv4 for real process tests")
        cls.tmp = tempfile.TemporaryDirectory(prefix="awd-real-test-")
        cls.addClassCleanup(cls.tmp.cleanup)
        cls.root = Path(cls.tmp.name).resolve()
        cls.binary = cls.root / "desktopd"
        cls.helper = cls.root / "maintenance"
        subprocess.run(["go","build","-ldflags",f"-X main.version={VERSION}","-o",str(cls.binary),"."],cwd=SOURCE,check=True,timeout=120)
        subprocess.run(["go","build","-o",str(cls.helper),"maintenance_tool.go","device_job.go","transaction.go","cli_deploy.go","service.go","auth_config.go","boot.go","boot_magisk.go","udp_policy.go","util.go"],cwd=SOURCE,check=True,timeout=120)

    def setUp(self):
        self.testdir = Path(tempfile.mkdtemp(dir=self.root))
        self.states = []
        self.addCleanup(self.cleanup_services)

    def cleanup_services(self):
        for state in self.states:
            subprocess.run([str(self.binary),"-state-dir",str(state),"-service-action","stop"],capture_output=True,timeout=10)
        shutil.rmtree(self.testdir, ignore_errors=True)

    def state(self,name):
        path = self.testdir / name
        self.states.append(path)
        return path

    def address(self):
        with socket.socket() as s:
            s.bind((self.ip,0))
            return f"{self.ip}:{s.getsockname()[1]}"

    def job(self,state,request,binary=None):
        stage = self.testdir / (".awd-job-"+uuid.uuid4().hex)
        stage.mkdir(mode=0o700)
        if request["operation"]=="deploy":
            if binary is None:
                shutil.copy2(self.binary,stage/"desktopd")
            else:
                (stage/"desktopd").write_bytes(binary)
            for name in ("start.sh","stop.sh"):
                shutil.copy2(SOURCE/"deploy"/name,stage/name)
        (stage/"request.json").write_text(json.dumps(request),encoding="utf-8")
        args=["-state-dir",str(state)]
        subprocess.run([str(self.helper),"-submit-job",str(stage),*args],check=True,capture_output=True,timeout=10)
        p=subprocess.run([str(self.helper),"-wait-job",str(stage),*args],capture_output=True,text=True,timeout=100)
        result=json.loads((stage/"result.json").read_text())
        self.assertEqual(p.returncode==0,result["ok"],p.stderr)
        self.assertFalse((stage/"request.json").exists(),"completed job must not retain request secrets")
        return result

    def deploy(self,state,addr,binary=None,**kwargs):
        return self.job(state,{"operation":"deploy","version":VERSION,"address":addr,"replace":True,**kwargs},binary)

    def ready(self,state,addr):
        p=subprocess.run([str(self.binary),"-state-dir",str(state),"-service-action","ready"],capture_output=True,text=True,timeout=6)
        self.assertEqual(p.returncode,0,p.stderr)
        self.assertEqual(p.stdout.strip(),addr)

    def test_lock_auth_confirmation_identity_and_uninstall(self):
        a,b=self.state("a"),self.state("b")
        addr,other=self.address(),self.address()
        self.assertTrue(self.deploy(a,addr,auth_enabled=True,auth_password="中文")["ok"])
        self.ready(a,addr)
        original=(a/"auth.json").read_bytes()
        with (a/"update.lock").open("r+") as lock:
            self.fcntl.flock(lock,self.fcntl.LOCK_EX|self.fcntl.LOCK_NB)
            result=self.job(a,{"operation":"uninstall"})
            self.assertFalse(result["ok"])
            self.assertIn("busy",result["error"])
        self.assertFalse(self.deploy(a,addr,auth_enabled=False)["ok"])
        self.assertEqual((a/"auth.json").read_bytes(),original)
        self.ready(a,addr)
        self.assertTrue(self.deploy(b,other,auth_enabled=False)["ok"])
        self.ready(b,other)
        # A same-version health response from another real instance is invalid.
        old=(a/"health.port").read_bytes()
        try:
            (a/"health.port").write_bytes((b/"health.port").read_bytes())
            p=subprocess.run([str(self.binary),"-state-dir",str(a),"-service-action","ready"],capture_output=True,timeout=5)
            self.assertNotEqual(p.returncode,0)
        finally:
            (a/"health.port").write_bytes(old)
        self.ready(a,addr)
        # Conflicting public listener must never be accepted as the new instance.
        failed=self.deploy(a,other)
        self.assertFalse(failed["ok"])
        self.assertIn("restored",failed["error"])
        self.ready(a,addr)
        self.ready(b,other)
        self.assertEqual((a/"auth.json").read_bytes(),original)
        self.assertFalse((a/"deployment-recovery").exists())
        inode=(a/"update.lock").stat().st_ino
        self.assertTrue(self.job(a,{"operation":"uninstall"})["ok"])
        self.assertEqual((a/"update.lock").stat().st_ino,inode)
        self.assertEqual({x.name for x in a.iterdir()},{"update.lock","server.lock"})

    def test_same_version_bad_binary_and_first_install_rollback(self):
        a,b=self.state("a"),self.state("b")
        addr=self.address()
        self.assertTrue(self.deploy(a,addr,auth_enabled=True,auth_password="1")["ok"])
        target=a/"releases"/VERSION/"desktopd"
        original=hashlib.sha256(target.read_bytes()).digest()
        auth=(a/"auth.json").read_bytes()
        newaddr=self.address()
        result=self.deploy(a,newaddr,binary=b"not executable",auth_enabled=False,auth_change_confirmed=True)
        self.assertFalse(result["ok"])
        self.assertIn("restored",result["error"])
        self.ready(a,addr)
        self.assertEqual(hashlib.sha256(target.read_bytes()).digest(),original)
        self.assertEqual((a/"auth.json").read_bytes(),auth)
        self.assertFalse((a/"deployment-recovery").exists())
        self.assertFalse(self.deploy(b,self.address(),binary=b"not executable",auth_enabled=False)["ok"])
        self.assertFalse((b/"current").is_symlink())
        self.assertFalse((b/"auth.json").exists())
        self.assertFalse((b/"deployment-recovery").exists())

    def test_backup_failure_does_not_stop_old_service_and_auth_keeps_port(self):
        a=self.state("a")
        addr=self.address()
        self.assertTrue(self.deploy(a,addr,auth_enabled=True,auth_password="original")["ok"])
        pid=(a/"server.pid").read_bytes()
        auth=a/"auth.json"
        original=auth.read_bytes()
        other=self.testdir/"auth-source"
        other.write_bytes(original)
        auth.unlink()
        auth.symlink_to(other)
        try:
            result=self.deploy(a,addr,auth_enabled=False,auth_change_confirmed=True)
            self.assertFalse(result["ok"])
            self.assertIn("invalid live file",result["error"])
            self.assertEqual((a/"server.pid").read_bytes(),pid)
            self.assertEqual(auth.read_bytes(),original)
            self.assertFalse((a/"deployment-recovery").exists())
            self.ready(a,addr)
        finally:
            auth.unlink()
            auth.write_bytes(original)
        result=self.job(a,{"operation":"auth","auth_enabled":True,"auth_password":"a","auth_change_confirmed":True})
        self.assertTrue(result["ok"],result)
        self.assertEqual(result["address"],addr)
        self.ready(a,addr)
        self.assertEqual(json.loads(auth.read_text())["password"],"a")
        result=self.deploy(a,self.address(),preserve_port=True)
        self.assertTrue(result["ok"],result)
        self.assertEqual(result["address"],addr)
        self.ready(a,addr)

    def test_boot_start_uses_actual_service_and_disabling_prevents_restart(self):
        state=self.state("boot")
        addr=self.address()
        self.assertTrue(self.deploy(state,addr,auth_enabled=True,auth_password="boot-test")["ok"])
        args=[str(self.binary),"-state-dir",str(state),"-boot-action"]
        def boot(action,success=True):
            p=subprocess.run(args+[action],capture_output=True,text=True,timeout=35)
            self.assertEqual(p.returncode==0,success,p.stderr)
            return json.loads(p.stdout) if success else None
        self.assertFalse(boot("status")["enabled"])
        boot("enable",False) # Linux has no Android helper/authorization.
        # Inject an already enabled configuration fixture, not a mock of the
        # boot execution. All launch/health/lock operations are real Linux.
        cfg={"enabled":True,"address":addr,"enabled_boot_id":"previous-test-boot"}
        (state/"boot.json").write_text(json.dumps(cfg))
        self.assertEqual(boot("run")["result"],"running")
        old_pid=(state/"server.pid").read_bytes()
        self.assertEqual(boot("run")["result"],"running")
        self.assertEqual((state/"server.pid").read_bytes(),old_pid)
        subprocess.run([str(self.binary),"-state-dir",str(state),"-service-action","stop"],check=True,timeout=10)
        # Simulate stale/reused PID after reboot. Never signal this test process.
        (state/"server.pid").write_text(str(os.getpid())+"\n")
        with (state/"update.lock").open("r+") as lock:
            self.fcntl.flock(lock,self.fcntl.LOCK_EX|self.fcntl.LOCK_NB)
            boot("run",False)
        self.assertEqual(boot("run")["result"],"started")
        self.ready(state,addr)
        self.assertNotEqual((state/"server.pid").read_text().strip(),str(os.getpid()))
        self.assertTrue(boot("status")["restored"])
        original=(state/"auth.json").read_bytes()
        self.assertTrue(self.deploy(state,self.address(),preserve_port=True)["ok"])
        self.assertEqual(json.loads((state/"boot.json").read_text())["address"],addr)
        self.assertEqual((state/"auth.json").read_bytes(),original)
        self.assertFalse(boot("disable")["enabled"])
        self.ready(state,addr) # Disabling does not stop the current service.
        subprocess.run([str(self.binary),"-state-dir",str(state),"-service-action","stop"],check=True,timeout=10)
        self.assertEqual(boot("run")["result"],"disabled")
        self.assertFalse((state/"server.pid").exists())
