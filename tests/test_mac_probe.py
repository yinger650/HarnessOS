"""T03 offline checks. Never query the real login domain, listeners or power state."""
import io
import json
import os
from pathlib import Path
import runpy
import stat
import subprocess
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch


SCRIPT = Path(__file__).resolve().parents[1] / "platform/probe/mac_probe.py"
UID = 92571
PORT = "53482"
SECRET = b"PRIVATE_TOKEN=/Users/sensitive/test"


class ProbeCLI(unittest.TestCase):
    def test_non_mac_is_blocked(self):
        with (
            tempfile.TemporaryDirectory() as home,
            patch.dict(os.environ, {"HOS_HOME": home}),
            patch("sys.platform", "linux"),
            patch("sys.argv", [str(SCRIPT), "--port", PORT]),
            patch("sys.stdout", new_callable=io.StringIO) as stdout,
            patch("sys.stderr", new_callable=io.StringIO) as stderr,
            patch("subprocess.run") as commands,
        ):
            with self.assertRaises(SystemExit) as result:
                runpy.run_path(str(SCRIPT), run_name="__main__")
            self.assertEqual(result.exception.code, 1)
            self.assertEqual(stderr.getvalue(), "")
            self.assertEqual(json.loads(stdout.getvalue()), {
                "case": "T03", "status": "BLOCKED", "reason": "macos_required",
            })
            commands.assert_not_called()
            self.assertEqual(os.listdir(home), [])

    def test_private_home_rejects_link_with_trailing_slash(self):
        private_home = runpy.run_path(str(SCRIPT))["private_home"]
        with tempfile.TemporaryDirectory() as root:
            home = Path(root) / "home"
            home.mkdir(mode=0o700)
            link = Path(root) / "link"
            link.symlink_to(home, target_is_directory=True)
            with patch.dict(os.environ, {"HOS_HOME": str(home) + "/"}):
                self.assertTrue(private_home(os.getuid()))
            for suffix in ("", "/", "//", "/.", "/./", "/../home"):
                with self.subTest(suffix=suffix), patch.dict(os.environ, {"HOS_HOME": str(link) + suffix}):
                    self.assertFalse(private_home(os.getuid()))


class MacProbe(unittest.TestCase):
    def setUp(self):
        self.collect = runpy.run_path(str(SCRIPT))["collect"]
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.home = directory.name
        self.home_stat = SimpleNamespace(st_mode=stat.S_IFDIR | 0o700, st_uid=UID)
        self.console = SimpleNamespace(st_uid=UID)
        self.responses = {
            ("/usr/bin/uname", "-m"): (0, b"arm64\n", b""),
            ("/usr/bin/sw_vers", "-productVersion"): (0, b"15.1.2\n", b""),
            ("/bin/launchctl", "print", f"gui/{UID}"): (0, SECRET, b""),
            ("/usr/bin/pmset", "-g"): (
                0, b" displaysleep 15\n sleep   0 (sleep prevented by " + SECRET + b")\n", b""
            ),
            ("/usr/sbin/lsof", "-nP", "-Fp", f"-iTCP:{PORT}", "-sTCP:LISTEN"): (1, b"", b""),
        }

    def run_probe(self, port=PORT, uid=UID, access=True):
        def fake_run(argv, **options):
            self.assertFalse(options.get("shell"))
            self.assertEqual(options["env"], {"LC_ALL": "C", "PATH": "/usr/bin:/bin:/usr/sbin:/sbin"})
            self.assertEqual(options["stdin"], subprocess.DEVNULL)
            self.assertEqual(options["stderr"], subprocess.PIPE)
            self.assertLessEqual(options["timeout"], 5)
            if argv[0] in ("/bin/launchctl", "/usr/sbin/lsof"):
                self.assertEqual(options["stdout"], subprocess.DEVNULL)
            response = self.responses[tuple(argv)]
            if isinstance(response, Exception):
                raise response
            return subprocess.CompletedProcess(argv, *response)

        with (
            patch.dict(os.environ, {"HOS_HOME": self.home}),
            patch("sys.platform", "darwin"),
            patch("os.getuid", return_value=uid),
            patch("os.geteuid", return_value=uid),
            patch("os.lstat", return_value=self.home_stat) as lstat,
            patch("os.stat", return_value=self.console) as console,
            patch("os.access", return_value=access),
            patch("subprocess.run", side_effect=fake_run) as commands,
        ):
            report = self.collect(port)
        if commands.called:
            lstat.assert_called_once_with(self.home)
            console.assert_called_once_with("/dev/console")
            self.assertEqual(commands.call_count, len(self.responses))
        payload = json.dumps(report)
        for private in [str(UID), PORT, SECRET.decode(), self.home]:
            self.assertNotIn(private, payload)
        return report

    def test_read_only_baseline_and_redaction(self):
        report = self.run_probe()
        self.assertEqual(report["status"], "RECORDED")
        self.assertEqual(report["case"], "T03")
        self.assertEqual(report["checks"], {
            "architecture": "arm64", "macos_version": "15.1.2",
            "gui_domain": True, "active_console": True, "private_home": True,
            "idle_sleep_minutes": 0, "tcp_listener": "not_observed",
        })
        self.assertEqual(set(report["manual"]), {"desktop", "tcc", "login_keychain"})

    def test_root_and_invalid_ports_do_not_run_commands(self):
        self.responses.clear()
        self.assertEqual(self.run_probe(uid=0)["reason"], "test_user_required")
        for port in (None, "", "0", "65536", "1;id", "-1"):
            with self.subTest(port=port):
                report = self.run_probe(port)
                self.assertEqual(report["status"], "BLOCKED")
                self.assertEqual(report["reason"], "test_port_required")

    def test_desktop_and_directory_boundaries(self):
        self.console.st_uid = 0
        for mode, owner, access in (
            (stat.S_IFDIR | 0o755, UID, True),
            (stat.S_IFLNK | 0o700, UID, True),
            (stat.S_IFDIR | 0o700, 0, True),
            (stat.S_IFDIR | 0o700, UID, False),
        ):
            with self.subTest(mode=mode, owner=owner, access=access):
                self.home_stat.st_mode, self.home_stat.st_uid = mode, owner
                report = self.run_probe(access=access)
                self.assertEqual(report["status"], "BLOCKED")
                self.assertIs(report["checks"]["active_console"], False)
                self.assertIs(report["checks"]["private_home"], False)

    def test_failed_or_malformed_checks_preserve_other_results(self):
        uname, version, gui, power, listener = self.responses
        self.responses[uname] = (0, b"arm64\n" + SECRET, b"")
        self.responses[version] = (0, b"15.1 " + SECRET, b"")
        self.responses[gui] = (113, SECRET, SECRET)
        self.responses[power] = (0, b" displaysleep 5\n", b"")
        self.responses[listener] = (1, b"", SECRET)
        report = self.run_probe()
        self.assertEqual(report["status"], "BLOCKED")
        self.assertTrue(report["checks"]["private_home"])
        for field in ("architecture", "macos_version", "gui_domain", "idle_sleep_minutes", "tcp_listener"):
            self.assertIsNone(report["checks"][field])
            self.assertTrue(report["reasons"][field])

    def test_missing_tools_timeout_and_occupied_port(self):
        uname, version, gui, power, listener = self.responses
        self.responses[uname] = (0, b"x86_64\n", b"")
        self.responses[version] = FileNotFoundError(SECRET)
        self.responses[gui] = PermissionError(SECRET)
        self.responses[power] = subprocess.TimeoutExpired("pmset", 3, output=SECRET)
        self.responses[listener] = (0, SECRET, b"")
        report = self.run_probe()
        self.assertEqual(report["status"], "BLOCKED")
        self.assertEqual(report["checks"]["architecture"], "x86_64")
        self.assertEqual(report["checks"]["tcp_listener"], "observed")
        self.assertEqual(report["reasons"]["macos_version"], "missing")
        self.assertEqual(report["reasons"]["gui_domain"], "permission_denied")
        self.assertEqual(report["reasons"]["idle_sleep_minutes"], "timeout")
