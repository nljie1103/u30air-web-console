"""Keep the production WebView2 adapter and worker allowlist in sync."""
import ast
from pathlib import Path
import re
import unittest

ROOT = Path(__file__).resolve().parents[1]


class TestRPCContract(unittest.TestCase):
    def test_production_adapter_matches_worker_allowlist(self):
        tree = ast.parse((ROOT / "worker.py").read_text(encoding="utf-8"))
        assignment = next(n for n in tree.body if isinstance(n, ast.Assign)
                          and any(isinstance(t, ast.Name) and t.id == "METHODS" for t in n.targets))
        backend = ast.literal_eval(assignment.value.args[0])
        html = (ROOT / "frontend" / "index.html").read_text(encoding="utf-8")
        source = re.search(r"const methods\s*=\s*\[(.*?)\];", html, re.S)
        self.assertIsNotNone(source)
        adapter = re.findall(r"'([a-z_]+)'", source.group(1))
        self.assertEqual(len(adapter), len(set(adapter)), "duplicate adapter RPC")
        self.assertEqual(set(adapter), set(backend) | {"choose_adb", "choose_local_zip", "choose_apk"})
        for method in ("read_boot", "configure_boot", "setup_boot_helper"):
            self.assertIn(method, adapter)
