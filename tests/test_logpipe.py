"""Run the actual log reader, supervisor and service fixtures."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]


class LogPipeTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        with tempfile.TemporaryDirectory() as home:
            result = subprocess.run(
                ["go", "test", "-mod=readonly", "-count=1", "-timeout=60s",
                 "-json", "./internal/logpipe"],
                cwd=ROOT, env=dict(os.environ, HOS_HOME=home), timeout=180,
                capture_output=True, text=True,
            )
        if result.returncode:
            raise AssertionError(result.stderr + result.stdout)
        cls.passed = {
            event["Test"] for event in map(json.loads, result.stdout.splitlines())
            if event.get("Test") and event["Action"] == "pass"
            and event["Package"].endswith("/internal/logpipe")
        }

    def test_supervisor_exit(self):
        self.assertIn("TestSupervisorExit", self.passed)
        self.assertIn("TestWaitDoesNotBreakWriters", self.passed)

    def test_redaction_and_delivery(self):
        self.assertIn("TestLiveAndFinalTail", self.passed)
        self.assertIn("TestMaximumLine", self.passed)
        self.assertIn("TestDroppedIsReported", self.passed)

    def test_private_startup_and_cleanup(self):
        self.assertIn("TestInvalidDestination", self.passed)
        self.assertIn("TestHandshakeTimeout", self.passed)
        self.assertIn("TestPrivateEntrypoint", self.passed)
        self.assertIn("TestFailedLaunchReleasesPipe", self.passed)
