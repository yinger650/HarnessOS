import json
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

KIT = Path(__file__).resolve().parents[1] / '.agents/skills/hos-service'


class ReportTest(unittest.TestCase):
    def test_unexpected_error_creates_private_draft(self):
        """A missing template fails before the first verify() call."""
        with tempfile.TemporaryDirectory(prefix='private-customer-') as tmp:
            root = Path(tmp)
            shutil.copytree(KIT, root / 'kit', ignore=shutil.ignore_patterns('job.yaml'))
            result = subprocess.run(
                [sys.executable, str(root/'kit/scripts/smoke.py'), '--out', str(root/'out')],
                capture_output=True, timeout=20,
            )
            self.assertNotEqual(result.returncode, 0)
            raw = (root/'out/report.json').read_text()
            report = json.loads(raw)
            self.assertFalse(report['passed'])
            self.assertEqual(report['checks'], [])
            self.assertEqual(report['failure']['error'], 'FileNotFoundError')
            self.assertEqual(report['failure']['stage'], '清单校验')
            draft = (root/'out/review.md').read_text()
            self.assertIn('FileNotFoundError', draft)
            self.assertIn('待验证', draft)
            self.assertNotIn('private-customer-', raw + draft)

    def test_previous_output_cannot_be_replaced(self):
        with tempfile.TemporaryDirectory() as tmp:
            report = Path(tmp) / 'report.json'
            report.write_text('original')
            result = subprocess.run([sys.executable, str(KIT/'scripts/smoke.py'), '--out', tmp],
                                    capture_output=True, timeout=20)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(report.read_text(), 'original')
