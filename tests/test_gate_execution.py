import io
import json
import sys
import tempfile
import unittest
from unittest.mock import patch
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / 'tools'))
import quality


class ExecutionTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.record = 'tests/changes/worker.yaml'
        self.test = 'tests/test_sample.py'
        self.ref = self.test + '::test_start'
        self.source = 'worker.py'
        self.changed = {self.record, self.test, self.source}
        (self.root / self.record).parent.mkdir(parents=True)
        (self.root / self.source).write_text('def start(): return 7')
        self.entry = dict(kind='feature', behavior='start returns 7', sources=[self.source],
                          tests=[self.ref], review='Exercised cold start and repeat calls.')
        (self.root / self.test).write_text('def test_start(): assert False')
        self.enterContext(patch.dict(sys.modules))
        self.enterContext(patch.object(sys, 'path', sys.path.copy()))
        sys.modules.pop('test_sample', None)

    def gate(self, record):
        (self.root / self.record).write_text(yaml.safe_dump([record]))
        return quality.evaluate(self.root, self.changed)

    def test_each_change_needs_review(self):
        (self.root / self.test).write_text('class TestWorker:\n    def test_start(self): pass')
        self.assertEqual([], self.gate(self.entry))
        for missing in (None, '  ', 'TODO', '待验证', [], False):
            self.assertTrue(self.gate(dict(self.entry, review=missing)), repr(missing))
        self.entry.pop('review')
        self.assertTrue(self.gate(self.entry))

    def test_undiscovered_and_skipped_methods_never_count(self):
        self.assertTrue(self.gate(self.entry), 'top-level assertion ignored by unittest')
        header = 'import unittest\nclass TestWorker(unittest.TestCase):\n'
        for body, passed in [('    @unittest.skip("ignored")\n    def test_start(self): pass', False),
                             ('    def test_start(self): self.fail("red")', False),
                             ('    def test_start(self): self.assertEqual(7, 7)', True)]:
            sys.modules.pop('test_sample', None)
            (self.root / self.test).write_text(header + body)
            errors = quality.run_tests(self.root, {self.ref}, stream=io.StringIO())
            self.assertEqual(not errors, passed, body)

    def test_unexecuted_references_and_empty_suite_fail_closed(self):
        (self.root / self.test).write_text('def test_start(): assert False')
        self.assertTrue(quality.run_tests(self.root, set(), stream=io.StringIO()))
        sys.modules.pop('test_sample', None)
        (self.root / self.test).write_text(
            'import unittest\nclass T(unittest.TestCase):\n    def test_start(self): pass')
        for ref in ['worker_test.go::TestStart', 'start.spec.ts::works', 'other.py::test_start']:
            self.assertTrue(quality.run_tests(self.root, {ref}, stream=io.StringIO()))

    def test_ruleset_requires_current_github_actions_check(self):
        ruleset = json.loads((ROOT / '.github/main.ruleset.json').read_text())
        self.assertEqual(ruleset['enforcement'], 'active')
        self.assertEqual(ruleset['target'], 'branch')
        self.assertEqual(ruleset['conditions']['ref_name'], dict(include=['refs/heads/main'], exclude=[]))
        self.assertFalse(ruleset['bypass_actors'])
        rules = {rule['type']: rule.get('parameters') for rule in ruleset['rules']}
        self.assertTrue({'pull_request', 'deletion', 'non_fast_forward'} <= rules.keys())
        status = rules['required_status_checks']
        self.assertTrue(status['strict_required_status_checks_policy'])
        workflow = yaml.safe_load((ROOT / '.github/workflows/quality.yml').read_text())
        self.assertIn('quality', workflow['jobs'])
        self.assertIn({'context': 'quality', 'integration_id': 15368}, status['required_status_checks'])


class IsolationTest(unittest.TestCase):
    def test_nested_discovery_preserves_real_test_module(self):
        real = object()
        path = list(sys.path)
        with patch.dict(sys.modules, {'test_sample': real}):
            case = ExecutionTest('test_undiscovered_and_skipped_methods_never_count')
            result = case.run()
            self.assertTrue(result.wasSuccessful(), result.errors)
            self.assertIs(sys.modules.get('test_sample'), real)
            self.assertEqual(sys.path, path)
