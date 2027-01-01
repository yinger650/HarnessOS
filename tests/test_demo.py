"""Execute the packaged sample worker tests, including the host page reader."""
import json
from pathlib import Path
import subprocess
import unittest


class DemoTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.result = subprocess.run(
            ["go", "test", "-mod=readonly", "-json", "-count=1", "./cmd/hos-demo"],
            cwd=Path(__file__).resolve().parents[1],
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, timeout=180,
        )

    def check_go_tests(self, *tests):
        self.assertEqual(self.result.returncode, 0, self.result.stdout)
        events = [json.loads(line) for line in self.result.stdout.splitlines()]
        passed = {e.get("Test") for e in events if e["Action"] == "pass"}
        self.assertTrue(set(tests) <= passed, self.result.stdout)

    def test_demo_manifest_and_progress(self):
        self.check_go_tests("TestExecutableAndReader", "TestCompletedHeartbeat")

    def test_demo_isolated_output(self):
        self.check_go_tests("TestInvalidHost", "TestRefuseExistingOutput", "TestOutputReplacement")
