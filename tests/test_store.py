import subprocess
import unittest
from pathlib import Path

class StoreTest(unittest.TestCase):
    def test_sqlite_transaction_and_recovery(self):
        result = subprocess.run(['go', 'test', '-count=1', '-v', './internal/store'],
                                cwd=Path(__file__).resolve().parents[1], capture_output=True, text=True, timeout=240)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        for name in ['AtomicReplay', 'CommitFailureNoSideEffect', 'InterruptedMigrationAndRecovery',
                     'ActiveRunAndRetention', 'RejectLinkedDatabase', 'PendingOperationIsolation', 'ReviewRefuseAncestorLink',
                     'ReviewRefuseSnapshotWithNewerSchema', 'ReviewNoWalLoss', 'ReviewAtomicAbortAndReplay']:
            self.assertIn('--- PASS: Test' + name + ' ', result.stdout)
