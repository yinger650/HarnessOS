"""Search the reviewed, bundled playbooks. Never execute text or open a user path."""
import argparse
import os
import re
from pathlib import Path

CASES = Path(__file__).resolve().parents[1] / 'references/knowledge'
SECTIONS = ('适用范围', '现象与影响', '复现步骤', '排查与根因', '修复与回退', '回归验证', '预防规则')
NAME = re.compile(r'KB-[a-z0-9]+(?:-[a-z0-9]+)*')
LIMIT = 16384


def search(query, folder=CASES):
    """All words must match. Prefer exact IDs and titles. Only ship reviewed cases."""
    query = query.strip().casefold()
    if not query or len(query) > 200 or not any(c.isalnum() for c in query):
        return []
    if folder.is_symlink():
        return []
    terms = query.split()
    matches = []
    for path in sorted(folder.glob('KB-*.md')):
        if not NAME.fullmatch(path.stem) or path.is_symlink() or not path.is_file():
            continue
        if path.stat().st_size > LIMIT:
            continue
        text = path.read_text(encoding='utf-8')
        heading = text.split('\n', 1)[0]
        if not heading.startswith('# ' + path.stem + ' ') or '待验证' in text:
            continue
        haystack = text.casefold()
        if all(term in haystack for term in terms):
            score = 2 if query == path.stem.casefold() else int(query in heading.casefold())
            matches.append((score, {'id': path.stem, 'content': text}))
    matches.sort(key=lambda x: -x[0])
    return [entry for _, entry in matches[:3]]


def draft(path, facts=''):
    """Write an exclusive, local draft. Never include raw logs, inputs or error messages."""
    path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    prompts = [
        '版本、平台、组件、发现渠道和脱敏的任务引用',
        '用户可见症状、错误短语、影响范围与严重度',
        '隔离环境中的最小输入、执行步骤、预期与实际',
        '证据、排除的假设和已证实的原因',
        '改动位置、可安全复用的解法、何时停止和如何回退',
        '先失败后通过的用例、命令、平台和结果，附 测试文件::测试名',
        '下一个 Agent 应先查什么、避免什么、何时不适用',
    ]
    with os.fdopen(os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), 'w', encoding='utf-8') as f:
        f.write('# KB-待验证 问题短标题\n\n本地草稿，脱敏、复现、验证及评审后再入库。\n')
        if facts:
            f.write('\n' + facts + '\n')
        for title, prompt in zip(SECTIONS, prompts):
            f.write(f'\n## {title}\n\n待验证 · {prompt}\n')


if __name__ == '__main__':
    p = argparse.ArgumentParser()
    cmd = p.add_subparsers(dest='command', required=True)
    cmd.add_parser('search').add_argument('query')
    cmd.add_parser('draft').add_argument('--out', type=Path, required=True)
    args = p.parse_args()
    if args.command == 'search':
        print('\n'.join(m['content'] for m in search(args.query)) or '没有匹配案例，请记录复现条件。')
    else:
        draft(args.out)
        print(args.out)
