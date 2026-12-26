"""Run the packaged fixture only, never execute an imported project."""
import argparse
import asyncio
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from datetime import datetime, timezone
from knowledge import draft
from mcp import ClientSession, StdioServerParameters
from mcp.client.stdio import stdio_client
from validate import REF, check, load, validate

HERE = Path(__file__).resolve().parent
tests = []
stage = '清单校验'


def structured(response):
    if response.isError or not isinstance(response.structuredContent, dict):
        raise RuntimeError('MCP tool error or missing structuredContent')
    return response.structuredContent


def verify(label, ok):
    tests.append({"name": label, "passed": bool(ok)})
    if not ok:
        raise RuntimeError(label)


async def bridge(manifest, raw):
    global stage
    stage = 'MCP 握手'
    config = StdioServerParameters(command=sys.executable, args=[str(HERE / 'bridge.py')])
    async with stdio_client(config) as (reader, writer):
        async with ClientSession(reader, writer) as client:
            await client.initialize()
            tools = {t.name for t in (await client.list_tools()).tools}
            stage = 'MCP 工具与知识库'
            case = await client.call_tool('hos_search_knowledge', {'query': 'KB-mcp-result'})
            expected_tools = {'hos_capabilities', 'hos_get_spec', 'hos_get_template',
                              'hos_validate', 'hos_search_knowledge'}
            hits = structured(case)['matches']
            verify("MCP 握手与工具清单", tools == expected_tools and hits
                   and hits[0]['id'] == 'KB-mcp-result')
            stage = 'MCP 能力'
            cap = await client.call_tool("hos_capabilities", {})
            verify("只读能力", structured(cap)['mode'] == 'contracts-only')
            stage = 'MCP 契约'
            schema = await client.call_tool("hos_get_spec", {"kind":"onepage"})
            verify("契约一致", structured(schema) == json.loads((REF/'onepage.schema.json').read_text()))
            stage = 'MCP 模板'
            template = await client.call_tool("hos_get_template", {"kind":"job"})
            verify("模板一致", template.content[0].text == manifest)
            stage = 'MCP 校验'
            for expected, page in [(True,raw),(False,raw.replace('digest-shadow','wrong-id'))]:
                res = await client.call_tool("hos_validate", {"manifest_yaml":manifest,"snapshot":json.loads(page)})
                verify("MCP 合法页面" if expected else "MCP 拒绝身份不符", structured(res)["valid"] is expected)


def job(root):
    manifest = (REF/'job.yaml').read_text()
    spec = load(manifest, True)
    spec.update(argv=[sys.executable,str(HERE / 'fixture.py')],cwd=str(root))
    verify("AI 清单", check(spec)['valid'])
    verify("缺页、重复键被拒绝", not validate(manifest.split('onePage:')[0])['valid']
           and not validate(manifest+'id: bad\n')['valid'])
    demo = ['本地模型调度','事件去重','本地模型调度']
    def run(name, records, rc, state, folder='output'):
        global stage
        stage = name
        data = root / folder
        data.mkdir(exist_ok=True)
        (data / 'input.json').write_text(json.dumps(records))
        page = root / (name + '.json')
        env = dict(HOME=str(root),PATH=os.defpath,HOS_SERVICE_ID=spec['id'],HOS_DATA_DIR=str(data),
                   HOS_ONEPAGE_FILE=str(page),HOS_LOGICAL_KEY='sample-01',HOS_RUN_ID=name,PYTHONUTF8='1')
        if rc == 8:
            env['FIXTURE_CRASH']='1'
        proc = subprocess.run(spec['argv'],cwd=root,env=env,timeout=10,check=False)
        frame = load(page.read_text())
        verify(name, proc.returncode == rc and check(spec,frame)['valid'] and frame['runId']==name
               and frame['state']==state and frame['sequence']==(1 if rc == 8 else 2))
        return frame
    run('写后崩溃',demo,8,'working')
    path = root / 'output/sample-01.txt'
    stamp = path.stat().st_mtime_ns
    run('恢复回放',demo,0,'succeeded')
    frame = run('重复投递',demo,0,'succeeded')
    run('同键异载荷',['另一份输入'],3,'blocked')
    verify('唯一产物与内容',path.stat().st_mtime_ns==stamp and path.read_text()==frame['report']['text']
           and frame['metrics'][1]['value']=='2')
    run('空输入',[],0,'succeeded','empty')
    run('格式异常',{},2,'failed','bad')
    asyncio.run(asyncio.wait_for(bridge(manifest,json.dumps(frame)),timeout=30))
    return frame


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--out',required=True,type=Path)
    out = parser.parse_args().out
    out.mkdir(parents=True,mode=0o700,exist_ok=False)
    report = dict(format='hos.devcheck/v1',scope='bundled-fixture',checks=tests,passed=False,
                  at=datetime.now(timezone.utc).isoformat())
    try:
        with tempfile.TemporaryDirectory() as tmp:
            frame = job(Path(tmp))
        stage = '产物写入'
        (out/'onepage.json').write_text(json.dumps(frame,ensure_ascii=False,indent=2))
        report.update(passed=True, snapshot=frame)
    except Exception as exc:
        error = type(exc).__name__
        report['failure'] = {'stage': stage, 'error': error}
        facts = f"UTC {report['at']} · 内置离线自检 · {stage} · {error} · 已记录 {len(tests)} 项检查"
        draft(out/'review.md', facts)
        raise
    finally:
        (out/'report.json').write_text(json.dumps(report,ensure_ascii=False,indent=2))
    print(f'PASS {len(tests)} checks: {out}/report.json')
