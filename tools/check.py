"""Validate documentation examples, references and release traceability."""
import csv, json, re, graphlib, os
from pathlib import Path
import sys
from jsonschema import Draft202012Validator as Validator
root=Path(__file__).resolve().parents[1]
sys.path.insert(0, str(root / '.agents/skills/hos-service/scripts'))
from validate import load
def table(p):
    with (root/p).open(encoding='utf-8-sig') as f:
        rows=list(csv.DictReader(f))
    d={r['id']:r for r in rows}
    assert rows and len(d)==len(rows),p
    return d
tasks=table('swarm/tasks.csv')
cases=table('tests/cases.csv')
results=table('tests/results.csv')
assert cases.keys()==results.keys()
deps={i:t['depends'].split() for i,t in tasks.items()}
for i,t in tasks.items():
    assert set(deps[i])<=tasks.keys(),i
    if t['status']=='READY':
        assert all(tasks[p]['status']=='DONE' for p in deps[i]),i
    assert t['tests'] and set(t['tests'].split())=={k for k,c in cases.items() if c['task']==i},i
assert all(c['task'] in tasks for c in cases.values())
assert len(tuple(graphlib.TopologicalSorter(deps).static_order()))==len(tasks)
schema=json.loads((root/'contracts/service.schema.json').read_text())
Validator.check_schema(schema)
v=Validator(schema)
for f in ('worker','job','managed'):
    data=load((root/'examples'/f'{f}.yaml').read_text(), True)
    v.validate(data)
    for patch in [{'id':'../oops'},{'apiVersion':'bad'},{'unknown':1},
                  {'argv':['relative']} if f!='managed' else {'argv':['/bin/echo']}]:
        assert not v.is_valid({**data,**patch}),patch
def documentation():
    for folder, dirs, files in os.walk(root):
        dirs[:] = [d for d in dirs if d not in {'.git', '.venv', 'node_modules', 'dist', 'evidence'}]
        for file in files:
            path = Path(folder) / file
            if file.endswith('.md') and not path.is_symlink():
                yield path

for p in documentation():
    for link in re.findall(r'\]\(([^)]+)\)',p.read_text()):
        if '://' not in link:
            assert (p.parent/link.split('#')[0]).exists(),(p,link)
print('PASS',len(tasks),'tasks',len(cases),'cases, DAG, references, 3 valid and 12 invalid manifests')
ps=json.loads((root/'contracts/onepage.schema.json').read_text())
Validator.check_schema(ps)
pv=Validator(ps)
snapshot=json.loads((root/'examples/onepage.json').read_text())
pv.validate(snapshot)
for patch in [{'html':'<script>'},{'state':'invalid'},{'sequence':0},{'metrics':[{'label':'a','value':'b'}]*4},{'title':'x'*61}]:
    assert not pv.is_valid({**snapshot,**patch})
for kind in ('worker','job'):
    native=load((root/f'examples/{kind}.yaml').read_text(), True)
    del native['onePage']
    assert not v.is_valid(native)
    del native['profile']
    v.validate(native)
print('PASS One Page v1, five invalid snapshots, AI declaration enforcement and legacy manifests')
kit = root / '.agents/skills/hos-service'
for path in ('contracts/onepage.schema.json','contracts/service.schema.json','examples/job.yaml','examples/worker.yaml','examples/onepage.json','docs/09-onepage.md'):
    src = root / path
    target = kit / 'references' / ('onepage.md' if src.suffix == '.md' else src.name)
    assert src.read_bytes() == target.read_bytes(), path
print('PASS Codex Skill references')
