"""Check redacted T04 inventory from stdin. Never inspect the host or operate a service."""
import json
import re
import sys


class Blocked(ValueError):
    """Contains only a constant field name, never untrusted input."""


def require(condition, field):
    if not condition:
        raise Blocked(field)


def unique_keys(pairs):
    result = dict(pairs)
    require(len(result) == len(pairs), 'duplicate-key')
    return result


def fields(item, names, field):
    require(isinstance(item, dict) and item.keys() == set(names.split()), field)


def alias(value, prefix, field):
    require(isinstance(value, str) and re.fullmatch(prefix + '-[0-9]{3}', value), field)


def claim(seen, value, prefix, field):
    alias(value, prefix, field)
    require(value not in seen, field)
    seen.add(value)


def active_trigger(triggers):
    require(isinstance(triggers, list), 'triggers')
    seen, active = set(), []
    for item in triggers:
        fields(item, 'id source state', 'triggers')
        claim(seen, item['id'], 'trigger', 'triggers')
        require(item['source'] in ('openclaw', 'launchd', 'cron', 'queue', 'webhook',
                                   'manual', 'hos'), 'triggers')
        require(item['state'] in ('active', 'disabled'), 'triggers')
        if item['state'] == 'active':
            require(item['source'] != 'hos', 'triggers')
            active.append(item['id'])
    require(len(active) == 1, 'triggers')
    return active


def inspect_card(card, units, targets, switches):
    fields(card, 'id owner profile source kind classification audit triggers context tools '
           'credentials legacyWriter outputs receipt offlineReplay oldOutput rollback', 'card')
    claim(units, card['id'], 'unit', 'id')
    for key, prefix in [('owner', 'role'), ('profile', 'profile'), ('source', 'source'),
                        ('audit', 'proof'), ('legacyWriter', 'writer'), ('receipt', 'receipt')]:
        alias(card[key], prefix, key)
    require(card['kind'] in ('job', 'worker'), 'kind')
    require(card['classification'] in ('ai', 'ordinary'), 'classification')
    trigger = active_trigger(card['triggers'])

    context, tools = card['context'], card['tools']
    require(isinstance(context, list) and context, 'context')
    for value in context:
        require(value in ('snapshot', 'file', 'clock', 'model', 'shared-service',
                          'session', 'memory', 'gateway'), 'context')
    require(isinstance(tools, list), 'tools')
    for tool in tools:
        alias(tool, 'tool', 'tools')

    writes = False
    credentials = []
    require(isinstance(card['credentials'], list), 'credentials')
    for item in card['credentials']:
        fields(item, 'ref source access', 'credentials')
        alias(item['ref'], 'cred', 'credentials')
        require(item['ref'] not in credentials, 'credentials')
        require(item['source'] in ('keychain', 'env', 'file', 'profile', 'service'), 'credentials')
        require(item['access'] in ('read', 'write'), 'credentials')
        credentials.append(item['ref'])
        writes |= item['access'] == 'write'

    outputs = []
    require(isinstance(card['outputs'], list) and card['outputs'], 'outputs')
    for item in card['outputs']:
        fields(item, 'target effect writers', 'outputs')
        claim(targets, item['target'], 'target', 'outputs')
        require(item['writers'] == [card['legacyWriter']], 'outputs')
        require(item['effect'] in ('artifact', 'shared-write', 'external', 'queue-ack'), 'outputs')
        writes |= item['effect'] != 'artifact'
        outputs.append(item['target'])

    rollback = card['rollback']
    if rollback is not None:
        fields(rollback, 'owner scope switch proof', 'rollback')
        require(rollback['scope'] == 'unit', 'rollback')
        claim(switches, rollback['switch'], 'switch', 'rollback')
        alias(rollback['owner'], 'role', 'rollback')
        alias(rollback['proof'], 'proof', 'rollback')
    for field in ('offlineReplay', 'oldOutput'):
        if card[field] is not None:
            alias(card[field], 'proof', field)

    blockers = []
    if card['offlineReplay'] is None:
        blockers.append('offlineReplay')
    if writes:
        blockers.append('writes')
    if 'session' in context or 'memory' in context:
        blockers.append('session')
    if rollback is None:
        blockers.append('rollback')
    score = 5 - len(blockers) - (card['oldOutput'] is None)
    if 'gateway' in context:
        blockers.append('gateway')
    return {'id': card['id'], 'score': score, 'blockers': blockers,
            'graph': [trigger, context + credentials, tools, outputs, [card['receipt']]]}


def inspect_inventory(data):
    fields(data, 'mode scope authorization cards', 'inventory')
    require(data['scope'] == 'inventory-only', 'authorization')
    if data['mode'] == 'fixture':
        require(data['authorization'] == 'fixture', 'authorization')
    else:
        require(data['mode'] == 'redacted', 'mode')
        alias(data['authorization'], 'grant', 'authorization')
    require(isinstance(data['cards'], list) and data['cards'], 'cards')
    units, targets, switches = set(), set(), set()
    cards = [inspect_card(card, units, targets, switches) for card in data['cards']]
    eligible = [card for card in cards if not card['blockers']]
    best = max((card['score'] for card in eligible), default=None)
    return {'mode': data['mode'], 'status': 'OFFLINE_ONLY', 'cards': cards,
            'shortlist': [card['id'] for card in eligible if card['score'] == best]}


def main():
    try:
        raw = sys.stdin.buffer.read(65537)
        require(len(raw) <= 65536, 'size')
        report = inspect_inventory(json.loads(raw.decode('utf-8'), object_pairs_hook=unique_keys))
    except (ValueError, RecursionError) as exc:
        error = str(exc) if isinstance(exc, Blocked) else 'json'
        print(json.dumps({'status': 'BLOCKED', 'error': error}))
        return 2
    print(json.dumps(report))
    return 0 if report['shortlist'] else 1


if __name__ == '__main__':
    raise SystemExit(main())
