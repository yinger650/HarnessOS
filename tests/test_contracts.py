import os
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

import yaml
from jsonschema import Draft202012Validator

ROOT = Path(__file__).resolve().parents[1]
KIT = ROOT / '.agents/skills/hos-service'
sys.path.insert(0, str(KIT / 'scripts'))
import validate


def example(name):
    return (ROOT / 'examples' / name).read_text()


def command(*args, **kwargs):
    return subprocess.run(args, cwd=ROOT, check=True, capture_output=True, text=True,
                          timeout=150, **kwargs).stdout


class ContractsTest(unittest.TestCase):
    def test_skill_and_schema_reject_traversal_without_rejecting_literal_args(self):
        for kind in ('worker', 'job'):
            raw = example(kind + '.yaml')
            base = yaml.safe_load(raw)
            bad = [raw + 'id: another\n', raw + '---\n{}', raw + 'a: &a 1\n',
                   raw.replace('hos.dev/v1', 'hos.dev/v99'), raw + 'x' * 65536]
            bad.extend(json.dumps(dict(base, **patch)) for patch in (
                {'argv': ['/opt/../bin/job']}, {'cwd': '/opt/jobs/..'}, {'argv': ['/bin/x', 'bad\0']},
                {'argv': ['../run']}, {'id': '../not-a-service'}))
            for data in bad:
                self.assertFalse(validate.validate(data)['valid'], data[:130])
            literal = dict(base, argv=['/bin/echo', '$(echo x); | && > &', '../literal'])
            self.assertTrue(validate.validate(json.dumps(literal))['valid'])

    def test_ai_one_page_and_legacy(self):
        for kind in ('worker', 'job'):
            data = yaml.safe_load(example(kind + '.yaml'))
            self.assertTrue(validate.check(data)['valid'])
            del data['onePage']
            self.assertFalse(validate.check(data)['valid'])
            del data['profile']
            self.assertTrue(validate.check(data)['valid'])
        self.assertTrue(validate.validate(example('managed.yaml'))['valid'])
        for schema in ['onepage.schema.json', 'service.schema.json']:
            self.assertEqual((ROOT / 'contracts' / schema).read_bytes(), (KIT / 'references' / schema).read_bytes())
            self.assertIn('/v1/', validate.SCHEMAS[schema.split('.')[0]]['$id'])

    def test_executable_go_contracts(self):
        out = command('go', 'test', '-v', '-count=1', './contracts')
        for name in ('TestRoundTrip', 'TestRejectInvalid', 'TestLiteralArguments', 'TestEmbeddedSchemaCompiles'):
            self.assertIn('--- PASS: ' + name, out)

    def test_typescript_round_trip_and_drift(self):
        command('python3', 'tools/generate.py', '--check')
        command('node_modules/.bin/tsc', '-p', 'tsconfig.json')
        fixtures = [validate.load(example(kind + '.yaml'), True) for kind in ['worker', 'job', 'managed']]
        fixtures.append(json.loads(example('onepage.json')))
        data = json.loads(command('node', 'dist/types/tests/roundtrip.js'))
        self.assertEqual(fixtures, data)

    def test_command_skeleton_and_no_implicit_start(self):
        with tempfile.TemporaryDirectory() as tmp:
            for name in ('hos', 'hosd'):
                binary = str(Path(tmp) / name)
                command('go', 'build', '-buildvcs=false', '-o', binary, './cmd/' + name)
                self.assertIn('0.1.0-dev', command(binary, '--version'))
                with self.assertRaises(subprocess.CalledProcessError) as err:
                    command(binary, 'start', 'anything', env=dict(os.environ, HOS_HOME=str(Path(tmp).resolve())))
                self.assertEqual(err.exception.returncode, 5 if name == 'hos' else 2)
                if name == 'hos':
                    self.assertIn('hosd unavailable', err.exception.stderr)
                self.assertFalse((Path(tmp)/'hos.sock').exists())
                self.assertFalse((Path(tmp)/'hos.sqlite').exists())
            hos = str(Path(tmp) / 'hos')
            self.assertTrue(json.loads(command(hos, 'validate', 'examples/worker.yaml'))['valid'])
            invalid = Path(tmp) / 'bad.yaml'
            invalid.write_text(example('worker.yaml') + 'id: private-sentinel\n')
            with self.assertRaises(subprocess.CalledProcessError) as err:
                command(hos, 'validate', str(invalid))
            self.assertEqual(err.exception.returncode, 2)
            self.assertNotIn('private-sentinel', err.exception.stdout + err.exception.stderr)

    def test_control_plane_and_one_page(self):
        from openapi_spec_validator import validate as check_api
        doc = yaml.safe_load((ROOT / 'contracts/openapi.yaml').read_text())
        self.assertEqual(doc['openapi'], '3.1.0')
        check_api(doc, base_uri=(ROOT / 'contracts/openapi.yaml').as_uri())
        param = doc['components']['parameters']['Id']['schema']
        self.assertFalse(Draft202012Validator(param).is_valid('job\n'))
        paths = doc['paths']
        service = '/services/{id}'
        for suffix, verb in [('', 'put'), ('', 'delete'), ('/actions', 'post'), ('/override', 'put')]:
            op = paths[service + suffix][verb]
            self.assertIn({'$ref': '#/components/parameters/Key'}, op['parameters'])
            self.assertIn('409', op['responses'])
            self.assertIn('412', op['responses'])
        self.assertIn('201', paths[service]['put']['responses'])
        self.assertIn('202', paths[service + '/actions']['post']['responses'])
        self.assertIn('304', paths[service + '/one-page']['get']['responses'])
        action = Draft202012Validator(doc['components']['schemas']['Action'])
        self.assertFalse(action.is_valid({'action': 'run'}))
        self.assertTrue(action.is_valid({'action': 'run', 'logicalKey': 'day-a'}))
        self.assertFalse(action.is_valid({'action': 'exec'}))

    def test_reproducible_workflow(self):
        sys.path.insert(0, str(ROOT / 'tools'))
        import quality
        for path in ('go.mod', 'go.sum', 'tsconfig.json', 'package-lock.json', 'package.json',
                     'requirements-dev.txt', '.node-version',
                     '.agents/skills/hos-service/references/service.schema.json'):
            self.assertTrue(quality.needs_test(path), path)
        jobs = yaml.safe_load((ROOT / '.github/workflows/quality.yml').read_text())['jobs']
        steps = jobs['linux']['steps']
        self.assertTrue(any('setup-go' in step.get('uses', '') for step in steps))
        self.assertTrue(any('setup-node' in step.get('uses', '') for step in steps))
        self.assertIn('make', (ROOT / 'tools/verify.sh').read_text())
        self.assertIn('macos-', jobs['mac']['runs-on'])
        self.assertNotIn('needs', jobs['linux'])
        self.assertEqual(set(jobs['quality']['needs']), {'mac', 'linux'})
        self.assertEqual(jobs['quality']['if'], 'always()')
        gate = jobs['quality']['steps'][0]
        condition = 'test "$MAC" = success && test "$LINUX" = success'
        self.assertEqual(gate['run'], condition)
        self.assertEqual(gate['env'], {'MAC': '${{ needs.mac.result }}', 'LINUX': '${{ needs.linux.result }}'})
        for mac, linux in [('success', 'success'), ('failure', 'success'),
                           ('skipped', 'success'), ('success', 'cancelled'), ('success', 'failure')]:
            run = subprocess.run(['bash', '-ec', condition], env={'MAC': mac, 'LINUX': linux})
            self.assertEqual(run.returncode == 0, mac == linux == 'success')
        self.assertIn('go test', (ROOT / 'Makefile').read_text())

    def test_same_yaml_scalars_on_skill_and_cli(self):
        worker = example('worker.yaml')
        job = example('job.yaml')
        cases = [
            (job.replace('"01:30"', '12:34'), True),
            (worker.replace('19621', '1:30'), False),
            (worker.replace('fixture-worker', 'on'), True),
            (worker.replace('dependsOn: []', 'dependsOn: [fixture-worker]'), False),
            (worker.replace('19621', '0123'), False),
            (worker.replace('19621', '90'), True),
            (worker.replace('19621', '1.0'), False),
            (worker.replace('"--foreground"', 'yes'), True),
            (worker.replace('"--foreground"', '2026-01-01'), True),
            (worker.replace('19621', '0xFF'), False),
            (worker.replace('19621', '1e2'), False),
        ]
        with tempfile.TemporaryDirectory() as tmp:
            cli = str(Path(tmp) / 'hos')
            command('go', 'build', '-buildvcs=false', '-o', cli, './cmd/hos')
            path = Path(tmp) / 'input.yaml'
            for index, (raw, valid) in enumerate(cases):
                with self.subTest(case=index):
                    path.write_text(raw)
                    result = subprocess.run([cli, 'validate', path], capture_output=True, timeout=5)
                    self.assertEqual(result.returncode, 0 if valid else 2)
                    self.assertEqual((validate.validate(raw)['valid'], json.loads(result.stdout)['valid']),
                                     (valid, valid))

    def test_identifiers_require_a_full_string_match(self):
        fixtures = [('worker', {'id': 'fixture-worker\n'}), ('job', {'version': '0.1.0\n'}),
                    ('job', {'dependsOn': ['app\n']}), ('worker', {'secretRefs': ['key\n']}),
                    ('job', {'dailyUTC': '03:00\n'}), ('managed', {'adapterRef': 'redis\n'})]
        for kind, patch in fixtures:
            data = validate.load(example(kind + '.yaml'), True)
            with self.subTest(field=next(iter(patch))):
                self.assertFalse(validate.validate(json.dumps({**data, **patch}))['valid'])
        page = json.loads(example('onepage.json'))
        schema = Draft202012Validator(validate.SCHEMAS['onepage'])
        self.assertTrue(schema.is_valid(page))
        self.assertFalse(schema.is_valid(dict(page, serviceId='digest-shadow\n')))
        data = validate.load(example('worker.yaml'), True)
        data['argv'].append('multiline\nargument')
        self.assertTrue(validate.validate(json.dumps(data))['valid'])
