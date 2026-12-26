import subprocess
import sys
import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[1]


class PipelineTest(unittest.TestCase):
    def test_workflow_has_read_only_pull_request_checks(self):
        workflow = ROOT / '.github/workflows/quality.yml'
        data = yaml.safe_load(workflow.read_text())
        self.assertIn('pull_request', data['on'])
        self.assertNotIn('pull_request_target', data['on'])
        self.assertEqual(data['permissions'], {'contents': 'read'})
        steps = data['jobs']['quality']['steps']
        self.assertTrue(any('tools/verify.sh' in s.get('run', '') for s in steps))
        script = (ROOT / 'tools/verify.sh').read_text()
        for part in ('tools/check.py','tools/quality.py','unittest discover','scripts/smoke.py'):
            self.assertIn(part, script)

    def test_local_check_stops_on_missing_base(self):
        result = subprocess.run(['bash','tools/verify.sh','not-a-commit-for-this-test'],
                                cwd=ROOT, capture_output=True, timeout=12)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b'not-a-commit-for-this-test', result.stderr)

    def test_private_evidence_not_treated_as_repository_docs(self):
        import shutil
        import tempfile
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)/'source'
            shutil.copytree(ROOT, root, ignore=shutil.ignore_patterns(
                '.git', '.venv', 'evidence', 'node_modules', 'dist', '__pycache__'))
            for dirname in ('evidence', '.venv', 'node_modules'):
                (root/dirname).mkdir()
                (root/dirname/'note.md').write_text('[sample](private-missing-file)')
            command = [sys.executable, 'tools/check.py']
            result = subprocess.run(command, cwd=root, capture_output=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            (root/'docs/broken.md').write_text('[broken](not-in-repo.md)')
            self.assertNotEqual(subprocess.run(command, cwd=root, capture_output=True).returncode, 0)
