"""Check feature-to-test coverage and fix-to-playbook links for a Git diff."""
import argparse
import ast
from pathlib import Path
import re
import subprocess
import sys
import inspect
import unittest

import yaml

ROOT = Path(__file__).resolve().parents[1]
KIT = Path('.agents/skills/hos-service')
KB = KIT / 'references/knowledge'
sys.path.insert(0, str(ROOT / KIT / 'scripts'))
from knowledge import LIMIT, NAME, SECTIONS

RECORDS = Path('tests/changes')
CODE = set('.go .py .js .jsx .mjs .cjs .ts .tsx .vue .svelte .css .html .sql .rs .swift .sh .ps1'.split())
TEST_NAME = re.compile(r'test_.+\.py|.+_test\.(?:go|py)|.+\.(?:test|spec)\.[jt]sx?')
REF = re.compile(r'([\w./-]+)::([\w -]+)')


def needs_test(name):
    if name.startswith('.agents/skills/hos-service/references/') and name.endswith('.schema.json'):
        return True
    if name in ('go.mod', 'go.sum', '.node-version', 'package.json', 'package-lock.json',
                'tsconfig.json', 'requirements-dev.txt'):
        return True
    path = Path(name)
    if TEST_NAME.fullmatch(path.name) or name == 'Guide.html':
        return False
    return (path.suffix in CODE or name.startswith('contracts/') or
            name in ('Makefile', 'Dockerfile', '.github/main.ruleset.json', 'go.mod', 'go.sum',
                     'package.json', 'package-lock.json', 'tsconfig.json', 'requirements-dev.txt') or name.startswith('.github/workflows/'))


def safe_file(root, name):
    path = root / name
    return path.is_file() and path.resolve().is_relative_to(root.resolve()) and not path.is_symlink()


def python_test(text, symbol):
    return [ast.dump(node) for cls in ast.parse(text).body if isinstance(cls, ast.ClassDef)
            for node in cls.body
            if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)) and node.name == symbol]


def test_exists(root, ref, previous=None):
    match = REF.fullmatch(ref)
    if not match:
        return False
    file, symbol = match.groups()
    p = Path(file)
    if not TEST_NAME.fullmatch(p.name) or not safe_file(root, file):
        return False
    text = (root / file).read_text()
    if file.endswith('.py'):
        nodes = python_test(text, symbol)
        before = python_test((previous or {}).get(file, ''), symbol)
        return symbol.startswith('test_') and len(nodes) == 1 and nodes != before
    if file.endswith('.go'):
        return symbol.startswith('Test') and bool(re.search(r'^func\s+' + re.escape(symbol) + r'\s*\(', text, re.M))
    return bool(re.search(r"""\b(?:test|it)\s*\(\s*['"]""" + re.escape(symbol) + """['"]""", text))


def regression_refs(sections):
    return set(re.findall(r'[\w./-]+::[\w-]+', sections.get('回归验证', '')))


def case_sections(text):
    parts = re.split(r'^## (.+)$', text, flags=re.M)
    return dict(zip(parts[1::2], parts[2::2]))


def check_case(root, path):
    if not NAME.fullmatch(path.stem) or not safe_file(root, path) or (root/path).stat().st_size > LIMIT:
        return [f'{path}: invalid knowledge entry']
    text = (root/path).read_text()
    errors = []
    if not text.startswith('# ' + path.stem + ' ') or re.search(r'待验证|\b(?:TODO|TBD)\b', text):
        errors.append(f'{path}: unfinished entry or invalid heading')
    sections = case_sections(text)
    for name in SECTIONS:
        if not sections.get(name, '').strip():
            errors.append(f'{path}: missing {name}')
    refs = regression_refs(sections)
    if not refs or not all(test_exists(root, ref) for ref in refs):
        errors.append(f'{path}: invalid regression test reference')
    return errors


def run_tests(root, required, stream=None):
    """Only a successful TestCase method from the mapped file counts."""
    passed = set()

    class Result(unittest.TextTestResult):
        def addSuccess(self, test):
            super().addSuccess(test)
            method = getattr(test, test._testMethodName)
            if inspect.iscoroutinefunction(method) and not isinstance(test, unittest.IsolatedAsyncioTestCase):
                return
            path = Path(inspect.getfile(type(test))).resolve()
            if path.is_relative_to(root.resolve()):
                passed.add(f'{path.relative_to(root.resolve()).as_posix()}::{test._testMethodName}')

    suite = unittest.TestLoader().discover(str(root / 'tests'), pattern='test_*.py')
    result = unittest.TextTestRunner(stream=stream, resultclass=Result, verbosity=2).run(suite)
    errors = []
    if not result.wasSuccessful() or not result.testsRun:
        errors.append('Test suite failed or was empty')
    for ref in sorted(required - passed):
        errors.append(f'{ref}: mapped test did not execute successfully')
    return errors


def evaluate(root, changed, fix=False, previous=None, run=False):
    errors = []
    for case in sorted((root / KB).glob('*.md')):
        errors.extend(check_case(root, case.relative_to(root)))
    sources = {name for name in changed if needs_test(name)}
    covered = set()
    required = set()
    has_fix = False
    for name in sorted(changed):
        record = Path(name)
        if record.parent != RECORDS or record.suffix != '.yaml' or not safe_file(root, name):
            continue
        entries = yaml.safe_load((root / name).read_text())
        if not isinstance(entries, list) or not entries:
            errors.append(f'{name}: expected one entry per behavior')
            continue
        for entry in entries:
            if not isinstance(entry, dict) or entry.get('kind') not in ('feature', 'fix'):
                errors.append(f'{name}: use kind feature or fix')
                continue
            behavior = entry.get('behavior')
            if not isinstance(behavior, str) or not behavior.strip():
                errors.append(f'{name}: describe the behavior')
            review = entry.get('review')
            if not isinstance(review, str) or not review.strip() or re.search(
                    r'待验证|待补充|\b(?:TODO|TBD)\b', review, re.I):
                errors.append(f'{name}: include a review with results and risks')
            files = entry.get('sources')
            refs = entry.get('tests')
            if not isinstance(files, list) or not files or not all(isinstance(s, str) and s in sources for s in files):
                errors.append(f'{name}: link only changed source files')
                continue
            if not isinstance(refs, list) or not refs:
                errors.append(f'{name}: missing tests')
                continue
            for ref in refs:
                if not isinstance(ref, str) or ref.split('::')[0] not in changed or not test_exists(root, ref, previous):
                    errors.append(f'{name}: missing or unchanged test {ref}')
                else:
                    required.add(ref)
            if entry['kind'] == 'fix':
                has_fix = True
                lesson = entry.get('lesson', '')
                if not isinstance(lesson, str) or not NAME.fullmatch(lesson):
                    errors.append(f'{name}: a fix needs a lesson ID')
                    continue
                case = str(KB / (lesson + '.md'))
                if case not in changed or not safe_file(root, case):
                    errors.append(f'{name}: add or update {case}')
                elif regression_refs(case_sections((root / case).read_text())).isdisjoint(map(str, refs)):
                    errors.append(f'{name}: cite the regression test in {case}')
            covered.update(files)
    if fix and sources and not has_fix:
        errors.append('Fix PR requires a fix record and regression case')
    for name in sorted(sources - covered):
        errors.append(f'{name}: no test mapping in tests/changes/*.yaml')
    if run and not errors:
        errors.extend(run_tests(root, required))
    return errors


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--base', help='Git base commit; omit for playbook lint only')
    parser.add_argument('--fix', action='store_true')
    parser.add_argument('--run-tests', action='store_true', help='run unittest and verify every mapped result')
    args = parser.parse_args()
    changed = set()
    previous = {}
    if args.base:
        def git(*cmd):
            return subprocess.check_output(['git', *cmd], cwd=ROOT).decode().strip('\0\n')
        base = git('merge-base', '--', args.base, 'HEAD')
        changed.update(filter(None, git('diff', '--no-renames', '--name-only', '-z', base, '--').split('\0')))
        changed.update(filter(None, git('ls-files', '--others', '--exclude-standard', '-z').split('\0')))
        for name in git('diff', '--name-only', '--no-renames', '--diff-filter=M', '-z', base, '--').split('\0'):
            if TEST_NAME.fullmatch(Path(name).name) and name.endswith('.py'):
                previous[name] = git('show', f'{base}:{name}')
    errors = evaluate(ROOT, changed, args.fix, previous, run=args.run_tests)
    if errors:
        print(*errors, sep='\n', file=sys.stderr)
        return 1
    print(f'PASS knowledge base; {len(changed)} changed files' if args.base
          else 'PASS knowledge base only (use --base for change checks)')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
