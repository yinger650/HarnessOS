"""Run Chromium against production assets and an isolated same-origin API fixture."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import unittest

WEB = Path(__file__).resolve().parents[1] / "web"


class CatalogTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        env = os.environ.copy()
        chrome = env.get("CHROME_BIN") or env.get("CHROME_PATH") or shutil.which("chromium") or shutil.which("google-chrome")
        if chrome:
            env["CHROME_BIN"] = chrome
        if not (WEB / "node_modules/.bin/playwright").exists():
            subprocess.run(["npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund", "--prefer-offline"],
                           cwd=WEB, env=env, check=True)
        subprocess.run(["npm", "run", "build"], cwd=WEB, env=env, check=True)
        result = subprocess.run(["npm", "run", "--silent", "test", "--", "--reporter=json"],
                                cwd=WEB, env=env, capture_output=True, text=True)
        if result.returncode:
            raise AssertionError(result.stderr + result.stdout)
        report = json.loads(result.stdout)
        cls.passed = {
            spec["title"] for suite in report["suites"] for spec in suite["specs"]
            if spec["ok"] and any(run["status"] == "passed" for case in spec["tests"] for run in case["results"])
        }

    def test_keyboard_registration_lifecycle(self):
        for width in (390, 1440):
            self.assertIn(f"T26 keyboard lifecycle {width}", self.passed)
        self.assertIn("T26 validation and conflicts", self.passed)

    def test_disconnection_and_session(self):
        self.assertIn("T27 timeout and access revocation", self.passed)
        self.assertIn("T27 disconnect and reconnect", self.passed)
        self.assertIn("T27 session isolation and permissions", self.passed)

    def test_one_page_isolation(self):
        for width in (390, 1440):
            self.assertIn(f"T48 report and navigation {width}", self.passed)
        self.assertIn("T48 delayed, stale and wrong-run responses", self.passed)
        self.assertIn("T48 history and long titles", self.passed)
        self.assertIn("T48 malformed, private and missing snapshots", self.passed)

    def test_report_revision_updates(self):
        self.assertIn("T48 heartbeat preserves the reader", self.passed)
        self.assertIn("T48 superseded requests within one run", self.passed)

    def test_retired_job_identity(self):
        self.assertIn("T48 last job frame is bound and read only", self.passed)
        self.assertIn("T48 unbound job frames are unavailable", self.passed)
