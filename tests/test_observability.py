"""Check the named Go cases actually ran, including their platform code."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]


class ObservabilityTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        with tempfile.TemporaryDirectory() as home:
            result = subprocess.run(
                ['go', 'test', '-mod=readonly', '-json', '-count=1', './internal/metrics',
                 './internal/logs', './internal/manageddir'],
                cwd=ROOT, capture_output=True, text=True, timeout=180,
                env=dict(os.environ, HOS_HOME=home),
            )
        if result.returncode:
            raise AssertionError(result.stderr + result.stdout)
        cls.passed = {
            (event['Package'].rsplit('/', 1)[1], event['Test'])
            for event in map(json.loads, result.stdout.splitlines())
            if event['Action'] == 'pass' and 'Test' in event
        }

    def test_group_metrics(self):
        for name in ('TestSampleGroup', 'TestMissingOrChangedProcess', 'TestClockReset',
                     'TestProcessGroupFixture', 'TestBusyGroup', 'TestPSFormat', 'TestSharedTick'):
            self.assertIn(('metrics', name), self.passed)

    def test_log_redaction_rotation_and_tail(self):
        for name in ('TestSplitSecrets', 'TestRotationAndTail', 'TestRejectUnsafeLog',
                     'TestConcurrentTail', 'TestFloodFixture', 'TestTailBoundary'):
            self.assertIn(('logs', name), self.passed)

    def test_log_backpressure(self):
        for name in ('TestBlockedSink', 'TestRateAndWriteFailure'):
            self.assertIn(('logs', name), self.passed)

    def test_alert_restore_and_expiry(self):
        for name in ('TestOverrideAcrossRestart', 'TestOverrideLimits', 'TestAlerts'):
            self.assertIn(('metrics', name), self.passed)

    def test_logical_bytes_and_partial(self):
        self.assertIn(('manageddir', 'TestRejectLinksAndTraversal'), self.passed)
        self.assertIn(('metrics', 'TestDirectory'), self.passed)
        self.assertIn(('metrics', 'TestDirectoryPartial'), self.passed)

    def test_steady_mac_acceptance(self):
        steps = subprocess.run(['make', '-n', 'mac-test'], cwd=ROOT, text=True,
                               capture_output=True, check=True).stdout
        self.assertIn('HOS_T14_STEADY=1 go test', steps)
        self.assertIn('TestProcessGroupFixture', steps)
        self.assertIn(('metrics', 'TestProcessGroupFixture'), self.passed)

    def test_exited_group_is_unavailable(self):
        self.assertIn(('metrics', 'TestExitedPSFormat'), self.passed)
        if sys.platform.startswith('linux'):
            self.assertIn(('metrics', 'TestExitedBeforeReap'), self.passed)
            self.assertIn(('metrics', 'TestProcStat'), self.passed)
