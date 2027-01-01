"""B02 exercises the real Go runner, including its isolated child processes."""
import json
from pathlib import Path
import subprocess
import unittest


class RuntimeTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.result = subprocess.run(
            ["go", "test", "-mod=readonly", "-count=1", "-json", "./internal/runtime"],
            cwd=Path(__file__).resolve().parents[1],
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, timeout=120,
        )

    def check_go_tests(self, *names):
        self.assertEqual(self.result.returncode, 0, self.result.stdout)
        events = [json.loads(line) for line in self.result.stdout.splitlines()]
        passed = {e.get("Test") for e in events if e["Action"] == "pass"}
        self.assertTrue(set(names) <= passed, self.result.stdout)

    def test_group_and_independent_peer(self):
        self.check_go_tests("TestStopThreeGenerations", "TestStopGracefulAndConcurrent")

    def test_recovery_and_stale_identity(self):
        self.check_go_tests("TestRefuseStaleIdentity", "TestRecheckBeforeKill", "TestAdoptAndObserveExit")

    def test_gate_blocks_uncommitted_work(self):
        self.check_go_tests("TestAbortBeforeExec", "TestInterruptedParent")

    def test_absolute_paths_and_environment(self):
        self.check_go_tests("TestLiteralArgvAndEnvironment", "TestInvalidSpec", "TestExecFailure")

    def test_only_execute_approved_input(self):
        self.check_go_tests("TestFreezeValidatedInput")
