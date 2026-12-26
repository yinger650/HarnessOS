"""A04 isolation, fault injection and One Page playback on a clean checkout."""
from datetime import datetime
import hashlib
import json
import os
from pathlib import Path
import select
import signal
import subprocess
import sys
import tempfile
import unittest
import uuid

from jsonschema import Draft202012Validator

FIXTURES = Path(__file__).resolve().parent / "fixtures"
SCHEMA = FIXTURES.parents[1] / "contracts/onepage.schema.json"
# Check the replay command itself, including its imports, in an isolated interpreter.
OFFLINE = """
import runpy, sys
def offline(event, args):
    if event.startswith(("socket.", "subprocess.", "os.exec", "os.spawn", "os.system")):
        raise AssertionError(event)
sys.addaudithook(offline)
sys.argv = sys.argv[1:]
runpy.run_path(sys.argv[0], run_name="__main__")
"""


class FixtureTest(unittest.TestCase):
    def setUp(self):
        home = tempfile.TemporaryDirectory()
        self.addCleanup(home.cleanup)
        self.home = Path(home.name)
        self.env = dict(HOME=home.name, HOS_HOME=home.name, PATH=os.defpath,
                        HOS_RUN_ID=uuid.uuid4().hex, PYTHONUTF8="1")

    def replay(self, *args, code=0):
        cmd = [sys.executable, "-I", "-c", OFFLINE, FIXTURES / "replay.py", *args]
        proc = subprocess.run(cmd, env=self.env, cwd=self.home, capture_output=True, timeout=5)
        self.assertEqual(proc.returncode, code, proc.stderr)
        if code:
            self.assertEqual(proc.stdout, b"")
        return proc.stdout

    def test_digest_twice_offline(self):
        expected = json.loads((FIXTURES / "expected.json").read_bytes())
        first = self.replay("digest", "--sink", self.home)
        target = self.home / "digest.json"
        stamp = target.stat().st_mtime_ns
        self.assertEqual(self.replay("digest", "--sink", self.home), first)
        self.assertEqual(target.stat().st_mtime_ns, stamp)
        self.assertEqual(list(self.home.iterdir()), [target])
        self.assertEqual(json.loads(first), expected)
        self.assertEqual(hashlib.sha256(target.read_bytes()).hexdigest(), expected["sha256"])
        self.assertEqual([row["id"] for row in json.loads(target.read_bytes())], ["A", "B"])

    def test_digest_crash_recovery_and_conflict(self):
        self.replay("digest", "--sink", self.home, "--crash-after-write", code=8)
        target = self.home / "digest.json"
        before = target.stat()
        summary = json.loads(self.replay("digest", "--sink", self.home))
        self.assertEqual(summary["logicalKey"], "digest/2026-01-01/source-v1")
        self.assertEqual(target.stat().st_ino, before.st_ino)
        self.assertEqual(target.stat().st_mtime_ns, before.st_mtime_ns)
        target.write_bytes(b"other payload")
        self.replay("digest", "--sink", self.home, code=3)
        self.assertEqual(target.read_bytes(), b"other payload")

    def test_digest_rejects_links(self):
        other = self.home / "other"
        other.write_bytes(b"unrelated result")
        (self.home / "digest.json").symlink_to(other)
        self.replay("digest", "--sink", self.home, code=3)
        self.assertEqual(other.read_bytes(), b"unrelated result")
        self.replay("digest", "--sink", other, code=2)

    def test_page_recordings(self):
        validator = Draft202012Validator(json.loads(SCHEMA.read_bytes()))
        for name in ("normal", "empty", "error", "stale", "forbidden", "long"):
            with self.subTest(page=name):
                recording = json.loads(self.replay("page", name))
                self.assertEqual(recording, json.loads((FIXTURES / "pages" / f"{name}.json").read_bytes()))
                if name == "forbidden":
                    self.assertEqual(recording["status"], 403)
                    self.assertEqual(set(recording), {"status", "error"})
                    self.assertFalse(recording["error"]["retryable"])
                    continue
                self.assertEqual(recording["status"], 200)
                page = recording["snapshot"]
                if name == "empty":
                    self.assertIsNone(page)
                    self.assertIsNone(recording["receivedAt"])
                    continue
                validator.validate(page)
                self.assertLessEqual(len(json.dumps(page, ensure_ascii=False).encode()), 65536)
                self.assertEqual(page["serviceId"], "digest-shadow")
                self.assertEqual(page["state"], {"normal": "succeeded", "error": "failed",
                                                "long": "needs_review", "stale": "working"}[name])
                now, received = (datetime.fromisoformat(recording[key].replace("Z", "+00:00"))
                                 for key in ("clock", "receivedAt"))
                self.assertEqual((now - received).total_seconds() > 90, name == "stale")
                if name == "normal":
                    self.assertTrue(page["report"]["text"])
                if name == "long":
                    self.assertEqual(len(page["report"]["text"]), 12000)

    def test_page_selector_rejects_paths(self):
        self.replay("page", "../expected", code=2)
        self.assertEqual(list(self.home.iterdir()), [])


@unittest.skipUnless(os.name == "posix", "T06 requires POSIX signals")
class ProcessTest(unittest.TestCase):
    def setUp(self):
        home = tempfile.TemporaryDirectory()
        self.addCleanup(home.cleanup)
        self.run_id = uuid.uuid4().hex
        self.home = home.name
        self.env = dict(HOME=self.home, HOS_HOME=self.home, PATH=os.defpath,
                        HOS_RUN_ID=self.run_id, PYTHONUTF8="1")

    def start(self, mode, *args):
        proc = subprocess.Popen([sys.executable, FIXTURES / "process.py", mode, *args],
                                cwd=self.home, env=self.env, stdin=subprocess.DEVNULL,
                                stdout=subprocess.PIPE, stderr=subprocess.PIPE, bufsize=0)
        self.addCleanup(self.cleanup_worker, proc)
        return proc

    def cleanup_worker(self, proc):
        if proc.poll() is None:
            proc.kill()
        proc.communicate(timeout=5)

    def event(self, proc, expected):
        self.assertTrue(select.select([proc.stdout], [], [], 5)[0], expected)
        data = proc.stdout.readline()
        if not data:
            self.fail(f"missing {expected}: {proc.communicate(timeout=5)[1]!r}")
        line = json.loads(data)
        self.assertEqual(line["event"], expected)
        self.assertEqual(line["runId"], self.run_id)
        self.assertTrue({"at", "message", "level", "pid"} <= line.keys())
        return line

    def test_delay_and_normal_stop(self):
        for mode in ("normal", "delay"):
            with self.subTest(mode=mode):
                proc = self.start(mode)
                if mode == "delay":
                    self.event(proc, "waiting")
                    proc.send_signal(signal.SIGUSR1)
                self.assertEqual(self.event(proc, "ready")["pid"], proc.pid)
                proc.terminate()
                self.event(proc, "stopped")
                self.assertEqual(proc.wait(timeout=5), 0)

    def test_crash_and_log_flood(self):
        proc = self.start("crash")
        self.event(proc, "crash")
        self.assertEqual(proc.wait(timeout=5), 8)
        flood = self.start("flood")
        out, err = flood.communicate(timeout=5)
        self.assertEqual((flood.returncode, err), (0, b""))
        lines = out.splitlines()
        self.assertEqual(len(lines), 64)
        self.assertGreater(len(out), 512 * 1024)
        self.assertTrue(all(len(line) < 16384 and json.loads(line)["event"] == "burst"
                            for line in lines))

    def test_slow_stop_and_ignored_term(self):
        proc = self.start("slow-stop")
        self.event(proc, "ready")
        proc.terminate()
        self.event(proc, "stopping")
        self.assertIsNone(proc.poll())
        proc.send_signal(signal.SIGUSR1)
        self.event(proc, "stopped")
        self.assertEqual(proc.wait(timeout=5), 0)
        stubborn = self.start("ignore-term")
        self.event(stubborn, "ready")
        for _ in range(2):
            stubborn.terminate()
            self.event(stubborn, "ignored")
        stubborn.kill()
        self.assertEqual(stubborn.wait(timeout=5), -signal.SIGKILL)

    def test_worker_has_a_deadline(self):
        proc = self.start("ignore-term", "--timeout", "1")
        self.event(proc, "ready")
        self.event(proc, "timeout")
        self.assertEqual(proc.wait(timeout=5), 6)
        invalid = self.start("normal", "--timeout", "0")
        self.assertEqual(invalid.wait(timeout=5), 2)

    def test_child_reaped_before_parent_exits(self):
        proc = self.start("spawn")
        ready = [self.event(proc, "ready") for _ in range(2)]
        parent, child = sorted(ready, key=lambda msg: msg["pid"] != proc.pid)
        self.assertEqual(parent["pid"], proc.pid)
        self.assertEqual(child["ppid"], proc.pid)
        self.assertEqual(parent["child"], child["pid"])
        proc.terminate()
        reaped = self.event(proc, "reaped")
        self.assertEqual((reaped["child"], reaped["code"]), (child["pid"], 0))
        self.event(proc, "stopped")
        self.assertEqual(proc.wait(timeout=5), 0)
