"""Run the real local/browser authentication checks, including OS credentials."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]


class SessionTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        with tempfile.TemporaryDirectory() as home:
            result = subprocess.run(
                ['go', 'test', '-mod=readonly', '-count=1', '-json', './internal/session'],
                cwd=ROOT, env=dict(os.environ, HOS_HOME=home),
                timeout=150, capture_output=True, text=True,
            )
        if result.returncode:
            raise AssertionError(result.stderr + result.stdout)
        cls.passed = {
            row['Test'] for row in map(json.loads, result.stdout.splitlines())
            if row['Action'] == 'pass' and 'Test' in row
        }

    def test_unix_socket_identity(self):
        self.assertIn('TestSocketPeer', self.passed)
        self.assertIn('TestServerPeer', self.passed)
        self.assertIn('TestNonSocketDenied', self.passed)

    def test_fragment_exchange_and_replay(self):
        for name in ('TestBrowserFlow', 'TestOneUseAndExpiry', 'TestMalformedExchange'):
            self.assertIn(name, self.passed)

    def test_browser_origin_cookie_and_csrf(self):
        for name in ('TestBrowserBoundaries', 'TestUnauthorizedStreamsAndLogs',
                     'TestGateRejectsNonLoopback', 'TestStreamDeadline'):
            self.assertIn(name, self.passed)
