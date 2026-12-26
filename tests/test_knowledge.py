import asyncio
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPTS = Path(__file__).resolve().parents[1] / '.agents/skills/hos-service/scripts'
sys.path.insert(0, str(SCRIPTS))
import knowledge
import bridge


class KnowledgeTest(unittest.TestCase):
    def test_offline_lookup(self):
        for query in ('KB-smoke-report', 'FileNotFoundError 清单校验'):
            hit = knowledge.search(query)[0]
            self.assertEqual(hit['id'], 'KB-smoke-report')
            self.assertIn('回归验证', hit['content'])
            self.assertIn('预防规则', hit['content'])
        proc = subprocess.run([sys.executable, str(SCRIPTS/'knowledge.py'), 'search', 'structuredContent'],
                              capture_output=True, text=True, check=True)
        self.assertIn('KB-mcp-result', proc.stdout)

    def test_shared_symptom_ranking(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for key, text in [('KB-a', '自检中断\n复盘草稿自动生成'),
                              ('KB-b', '复盘草稿导致断链')]:
                (root / (key + '.md')).write_text(f'# {key} {text}\n')
            ids = [m['id'] for m in knowledge.search('复盘草稿', root)]
            self.assertEqual(ids, ['KB-b', 'KB-a'])
            self.assertEqual(knowledge.search('自检 复盘草稿', root)[0]['id'], 'KB-a')
            self.assertEqual(knowledge.search('KB-a', root)[0]['id'], 'KB-a')

    def test_no_path_or_private_draft_lookup(self):
        for query in ('', '..', '/etc/passwd', '.*', 'Z' * 300):
            self.assertEqual(knowledge.search(query), [])
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            private = root/'review.md'
            private.write_text('secret-example')
            (root/'KB-unsafe.md').symlink_to(private)
            self.assertEqual(knowledge.search('secret-example', root), [])

    def test_draft_is_private_and_exclusive(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp)/'review.md'
            knowledge.draft(path)
            self.assertIn('待验证', path.read_text())
            self.assertFalse(path.stat().st_mode & 0o077)
            with self.assertRaises(FileExistsError):
                knowledge.draft(path)

    def test_mcp_returns_solution_and_never_reads_a_path(self):
        result = bridge.hos_search_knowledge('structuredContent')
        self.assertEqual(result['matches'][0]['id'], 'KB-mcp-result')
        self.assertIn('根因', result['matches'][0]['content'])
        self.assertEqual(bridge.hos_search_knowledge('../../')["matches"], [])
        tools = asyncio.run(bridge.server.list_tools())
        tool = next(t for t in tools if t.name == 'hos_search_knowledge')
        self.assertTrue(tool.annotations.readOnlyHint)
        self.assertEqual(set(tool.inputSchema['properties']), {'query'})

    def test_structured_content_contract(self):
        """Regression for subscripting None when an MCP call has no object result."""
        class Response:
            isError = False
            structuredContent = None

        import smoke
        with self.assertRaisesRegex(RuntimeError, 'structuredContent'):
            smoke.structured(Response())
        Response.structuredContent = {'valid': False}
        self.assertEqual(smoke.structured(Response()), {'valid': False})
        Response.isError = True
        with self.assertRaises(RuntimeError):
            smoke.structured(Response())
