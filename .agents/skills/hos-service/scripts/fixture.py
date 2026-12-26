"""Offline test job with a local, idempotent file sink."""
import json
import os
from pathlib import Path

page = Path(os.environ['HOS_ONEPAGE_FILE'])
data = Path(os.environ['HOS_DATA_DIR'])
key = os.environ['HOS_LOGICAL_KEY']
if key != 'sample-01':
    raise ValueError("fixture key only")


def publish(seq, state, summary, **payload):
    frame = dict(version="hos.page/v1", serviceId=os.environ['HOS_SERVICE_ID'],
                 runId=os.environ['HOS_RUN_ID'], sequence=seq, state=state,
                 title="离线研究简报", summary=summary, **payload)
    tmp = page.with_suffix('.tmp')
    tmp.write_text(json.dumps(frame, ensure_ascii=False))
    tmp.replace(page)


publish(1, "working", "读取离线输入")
records = json.loads((data / 'input.json').read_text())
if not isinstance(records, list) or not all(isinstance(r, str) for r in records):
    publish(2, "failed", "输入格式错误")
    raise SystemExit(2)
rows = sorted(set(records))
target = data / (key + '.txt')
text = '\n'.join(rows) or '无新条目'
if target.exists() and target.read_text() != text:
    publish(2, "blocked", "业务键冲突，等待核对")
    raise SystemExit(3)
if not target.exists():
    with target.open('x') as f:
        f.write(text)
if os.getenv('FIXTURE_CRASH'):
    os._exit(8)
publish(2, "succeeded", f"处理 {len(records)} 条输入，保存 {len(rows)} 条内容",
        metrics=[{"label":"输入","value":str(len(records))},
                 {"label":"去重后","value":str(len(rows))}],
        report={"id":key,"label":"阅读简报","text":text})
