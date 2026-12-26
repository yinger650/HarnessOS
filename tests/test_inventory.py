"""T04 offline preflight. No system discovery or real service data."""
from copy import deepcopy
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

INVENTORY = Path(__file__).resolve().parents[1] / 'inventory' / 'redacted'


class InventoryTest(unittest.TestCase):
    def setUp(self):
        self.data = json.loads((INVENTORY / 'fixture.json').read_text())
        self.card = self.data['cards'][0]

    def check_cli(self, code=0, raw=None):
        payload = json.dumps(self.data).encode() if raw is None else raw
        with tempfile.TemporaryDirectory() as home:
            result = subprocess.run(
                [sys.executable, '-I', str(INVENTORY / 'check_inventory.py')],
                input=payload, capture_output=True, cwd=home, timeout=5,
                env={'HOME': home, 'HOS_HOME': home})
            self.assertEqual([], list(Path(home).iterdir()))
        self.assertEqual(code, result.returncode, result.stderr)
        self.assertEqual(b'', result.stderr)
        return json.loads(result.stdout)

    def second_card(self):
        other = deepcopy(self.card)
        other['id'] = 'unit-002'
        other['outputs'][0]['target'] = 'target-002'
        other['rollback']['switch'] = 'switch-002'
        other['triggers'][0]['id'] = 'trigger-003'
        self.data['cards'].append(other)
        return other

    def test_fixture_graph_and_scope(self):
        report = self.check_cli()
        self.assertEqual('fixture', report['mode'])
        self.assertEqual('OFFLINE_ONLY', report['status'])
        self.assertEqual(['unit-001'], report['shortlist'])
        first = report['cards'][0]
        self.assertEqual(5, first['score'])
        self.assertEqual([], first['blockers'])
        self.assertEqual([['trigger-001'], ['snapshot', 'model', 'cred-001'],
                          ['tool-001'], ['target-001'], ['receipt-001']], first['graph'])

    def test_requires_inventory_scope_and_redacted_authorization(self):
        self.assertEqual('BLOCKED', self.check_cli(
            2, (INVENTORY / 'template.json').read_bytes())['status'])
        self.data['mode'] = 'redacted'
        self.assertEqual('authorization', self.check_cli(2)['error'])
        self.data['authorization'] = 'grant-001'
        self.assertEqual('OFFLINE_ONLY', self.check_cli()['status'])
        self.data['scope'] = 'switch-production'
        self.assertEqual('authorization', self.check_cli(2)['error'])

    def test_rejects_unredacted_or_ambiguous_input_without_echo(self):
        marker = 'FAKE-PRIVATE-VALUE'
        cases = [
            {'owner': '/Users/' + marker},
            {'context': [marker]},
            {'credentials': [{'source': 'env', 'access': 'read', 'ref': marker}]},
            {'credentials': [dict(self.card['credentials'][0], value=marker)]},
            {'token': marker}, {'tools': [False]}, {'outputs': [None]},
            {'audit': None}, {'credentials': None},
        ]
        for case in cases:
            with self.subTest(field=next(iter(case))):
                self.data['cards'] = [dict(self.card, **case)]
                self.assertNotIn(marker, json.dumps(self.check_cli(2)))
        raw = (INVENTORY / 'fixture.json').read_bytes()
        for invalid in [b'\xff', b'{' + b'"mode": "FAKE-PRIVATE-VALUE",' + raw[1:],
                        raw + b' ' * 65536]:
            self.assertNotIn(marker, json.dumps(self.check_cli(2, invalid)))

    def test_exactly_one_active_legacy_trigger(self):
        first, second = self.card['triggers']
        for triggers in [[], [second], [first, dict(second, state='active')],
                         [first, dict(second, state='unknown')], [dict(first, source='hos')],
                         [first, dict(second, id=first['id'])]]:
            self.card['triggers'] = triggers
            self.assertEqual('triggers', self.check_cli(2)['error'])

    def test_one_known_legacy_writer_per_target(self):
        output = self.card['outputs'][0]
        for writers in [[], ['writer-002'], ['writer-001', 'writer-002'], ['unknown']]:
            output['writers'] = writers
            self.assertEqual('outputs', self.check_cli(2)['error'])
        output['writers'] = ['writer-001']
        self.second_card()['outputs'][0]['target'] = output['target']
        self.assertEqual('outputs', self.check_cli(2)['error'])

    def test_ranking_and_tie_require_human_decision(self):
        other = self.second_card()
        self.assertEqual(['unit-001', 'unit-002'], self.check_cli()['shortlist'])
        self.card['oldOutput'] = None
        report = self.check_cli()
        self.assertEqual([4, 5], [item['score'] for item in report['cards']])
        self.assertEqual([other['id']], report['shortlist'])
        other['rollback'] = None
        self.assertEqual(['unit-001'], self.check_cli()['shortlist'])

    def test_rollback_and_replay_blockers(self):
        for change, blocker in [
            ({'rollback': None}, 'rollback'),
            ({'offlineReplay': None}, 'offlineReplay'),
            ({'outputs': [dict(self.card['outputs'][0], effect='external')]}, 'writes'),
            ({'context': ['session', 'memory']}, 'session'),
            ({'credentials': [dict(self.card['credentials'][0], access='write')]}, 'writes'),
        ]:
            self.data['cards'] = [dict(self.card, **change)]
            report = self.check_cli(1)
            self.assertEqual([], report['shortlist'])
            self.assertEqual([blocker], report['cards'][0]['blockers'])
            self.assertEqual(4, report['cards'][0]['score'])

    def test_rejects_global_or_unverified_switch(self):
        original = self.card['rollback']
        for change in [{'scope': 'gateway'}, {'owner': None}, {'proof': None}]:
            self.card['rollback'] = dict(original, **change)
            self.assertEqual('rollback', self.check_cli(2)['error'])
        self.card['rollback'] = original
        self.second_card()['rollback']['switch'] = original['switch']
        self.assertEqual('rollback', self.check_cli(2)['error'])

    def test_gateway_blocks_even_a_high_score(self):
        self.card.update(kind='worker', classification='ordinary', context=['file'],
                         tools=[], credentials=[])
        self.assertEqual(['unit-001'], self.check_cli()['shortlist'])
        self.card['context'].append('gateway')
        report = self.check_cli(1)
        self.assertEqual([], report['shortlist'])
        self.assertEqual(5, report['cards'][0]['score'])
        self.assertEqual(['gateway'], report['cards'][0]['blockers'])
