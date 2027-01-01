"""T47 maps validated host projections to executed Go tests."""
import json
from pathlib import Path
import subprocess
import unittest


class NativePageTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.result = subprocess.run(
            ["go", "test", "-mod=readonly", "-count=1", "-json", "./internal/onepage"],
            cwd=Path(__file__).resolve().parents[1],
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, timeout=120,
        )

    def check_go_tests(self, *names):
        self.assertEqual(self.result.returncode, 0, self.result.stdout)
        results = [json.loads(line) for line in self.result.stdout.splitlines()]
        passed = {event.get("Test") for event in results if event["Action"] == "pass"}
        self.assertTrue(set(names) <= passed, self.result.stdout)

    def test_private_file_boundary(self):
        self.check_go_tests("TestFileBoundary", "TestDirectoryBinding", "TestOwner", "TestPrivateDirectory")

    def test_untrusted_frames(self):
        self.check_go_tests("TestRejectInvalidFrames", "TestSequenceAndIdentity")

    def test_host_time_and_final_frame(self):
        self.check_go_tests("TestHostClock", "TestLateRefresh", "TestFinalRead", "TestBadFinalFrame")

    def test_public_projection_and_concurrency(self):
        self.check_go_tests("TestProjection", "TestConcurrentRefresh")

    def test_resume_bound_snapshot(self):
        self.check_go_tests("TestResumeKeepsDeadline", "TestResumeRejectsReplay",
                            "TestResumeMatchesBothIDs", "TestResumeCorruptReceipt", "TestResumeHistory")
