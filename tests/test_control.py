"""Run and verify the controller's named Go tests against temporary SQLite homes."""
import json
from pathlib import Path
import subprocess
import unittest


class ControlTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        run = subprocess.run(
            ['go', 'test', '-json', '-mod=readonly', '-count=1', '-timeout=40s', './internal/control'],
            cwd=Path(__file__).resolve().parents[1], text=True, capture_output=True, timeout=150,
        )
        if run.returncode:
            raise AssertionError(run.stdout + run.stderr)
        cls.passed = {
            event['Test'] for event in map(json.loads, run.stdout.splitlines())
            if event['Action'] == 'pass' and 'Test' in event
        }

    def test_reconciliation_and_job_replay(self):
        for name in ['DependencyProtection', 'RestartBudgetSurvivesRecovery', 'StopDoesNotResurrect',
                     'JobDedupAndMissedTime', 'HealthChangesWithoutRestart', 'CrashRecoveryAndInterruptedJob']:
            self.assertIn('Test' + name, self.passed)

    def test_exit_and_failed_shutdown(self):
        for name in ['ReviewUnknownExit', 'AdoptedExitWithoutStatus', 'FailedStopDuringShutdown',
                     'VerifiedGoneCanStartManually']:
            self.assertIn('Test' + name, self.passed)

    def test_scheduler_reservation(self):
        self.assertIn('TestReservedJobCannotBeReplaced', self.passed)
        self.assertIn('TestReviewSchedulerInterruption', self.passed)

    def test_readiness_during_recovery(self):
        self.assertIn('TestReviewActiveManifest', self.passed)
        self.assertIn('TestReviewRestartConverges', self.passed)
        self.assertIn('TestPendingStartDuringRecovery', self.passed)

    def test_last_run_identity(self):
        self.assertIn('TestLastRunAfterConfirmedExit', self.passed)
