import subprocess
import unittest
from pathlib import Path


class ControlTest(unittest.TestCase):
    def test_reconciliation_and_job_replay(self):
        run = subprocess.run(['go','test','-v','-count=1','-timeout=40s','./internal/control'],
                             cwd=Path(__file__).resolve().parents[1],text=True,capture_output=True,timeout=150)
        self.assertEqual(run.returncode, 0, run.stdout + run.stderr)
        for name in ['DependencyProtection','RestartBudgetSurvivesRecovery','StopDoesNotResurrect',
                     'JobDedupAndMissedTime','HealthChangesWithoutRestart','CrashRecoveryAndInterruptedJob']:
            self.assertIn('--- PASS: Test' + name + ' ', run.stdout)
