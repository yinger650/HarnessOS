import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]/'tools'))
import quality


class GateTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.source = 'internal/service.py'
        self.test = 'tests/test_service.py'
        self.record = 'tests/changes/service.yaml'
        self.write(self.source, 'def calc(): return 2')
        self.write(self.test, 'class Calc:\n    def test_calc(self): assert calc() == 2')
        self.entry = dict(kind='feature', behavior='按配置计算资源预算', review='正常与越界测试均通过',
                          sources=[self.source], tests=[self.test+'::test_calc'])
        self.changed = {self.source, self.test, self.record}

    def write(self, file, text):
        path = self.root / file
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)

    def gate(self, *records, fix=False):
        import yaml
        self.write(self.record, yaml.safe_dump(list(records)))
        return quality.evaluate(self.root, self.changed, fix=fix)

    def test_requires_coverage_for_each_source(self):
        self.assertTrue(self.gate())
        self.assertEqual(self.gate(self.entry), [])
        self.changed.add('web/Card.tsx')
        self.assertTrue(self.gate(self.entry))
        self.changed = {'docs/guide.md'}
        self.assertEqual(self.gate(), [])

    def test_requires_changed_test_with_real_name(self):
        self.assertTrue(self.gate(dict(self.entry, tests=['../../bad.py::test_calc'])))
        self.assertTrue(self.gate(dict(self.entry, tests=[self.test+'::test_missing'])))
        self.changed.remove(self.test)
        self.assertTrue(self.gate(self.entry))

    def test_fix_needs_matching_changed_case(self):
        self.assertTrue(self.gate(self.entry, fix=True))
        fix = dict(self.entry, kind='fix')
        self.assertTrue(self.gate(fix))
        fix['lesson'] = 'KB-calc'
        self.assertTrue(self.gate(fix))
        case = str(quality.KB / 'KB-calc.md')
        self.write(case, '# KB-calc\n')
        self.changed.add(case)
        self.assertTrue(self.gate(fix))
        self.write(case, '# KB-calc 预算偏差\n' + ''.join(
            f'\n## {name}\n已实测，结果与声明一致。\n' for name in quality.SECTIONS))
        self.assertTrue(self.gate(fix))
        self.write(case, (self.root / case).read_text().replace(
            '## 回归验证', '## 回归验证\n' + self.test+'::test_calc'))
        self.assertEqual(self.gate(fix), [])
        self.assertTrue(self.gate(dict(fix, review='')))
        evidence = (self.root / case).read_text()
        self.write(case, evidence.replace('## 回归验证', '## 回归验证\n' +
            self.test + '::test_else\n## 其他'))
        self.write(self.test, (self.root / self.test).read_text() + '\n    def test_else(self): pass')
        self.assertTrue(self.gate(fix), 'regression section must cite the mapped method')
        self.changed.remove(case)
        self.assertTrue(self.gate(fix))

    def test_other_test_or_comment_is_not_enough(self):
        self.write(self.record, '- kind: feature\n  behavior: 新功能\n  review: 覆盖重复调用\n  sources: [internal/service.py]\n  tests: [tests/test_service.py::test_calc]\n')
        before = {self.test: 'class Calc:\n    def test_calc(self): assert calc() == 2  # old\n'}
        self.write(self.test, 'class Calc:\n    def test_calc(self): assert calc() == 2\ndef test_unrelated(): pass')
        self.assertTrue(quality.evaluate(self.root, self.changed, previous=before))
        self.write(self.test, 'class Calc:\n    def test_calc(self): assert calc() == 3')
        self.assertEqual(quality.evaluate(self.root, self.changed, previous=before), [])

    def test_draft_cannot_count_as_verified(self):
        case = str(quality.KB / 'KB-demo.md')
        self.write(case, '# KB-demo 待验证\n\n## 根因\nTODO\n')
        self.assertTrue(quality.evaluate(self.root, {case}))

    def test_mixed_changes_and_upcoming_languages(self):
        for source in ['cmd/hos/main.go','web/Card.vue','contracts/service.schema.json',
                       'prototype/HOS.html','.agents/skills/hos-service/scripts/bridge.py']:
            self.assertTrue(quality.evaluate(self.root, {source}), source)
