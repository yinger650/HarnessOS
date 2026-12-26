"""Collect a redacted, read-only T03 baseline from a logged-in macOS test user."""
import argparse
import json
import os
import re
import stat
import subprocess
import sys


def command(*argv, pattern=None):
    # Only collect stdout where we need an allowlisted scalar. In particular,
    # launchctl print can contain the login environment and service names.
    result = subprocess.run(
        argv, stdin=subprocess.DEVNULL,
        stdout=subprocess.PIPE if pattern else subprocess.DEVNULL,
        stderr=subprocess.PIPE, timeout=3,
        env={"LC_ALL": "C", "PATH": "/usr/bin:/bin:/usr/sbin:/sbin"},
    )
    if argv[0] == "/usr/sbin/lsof" and not result.stderr and result.returncode in (0, 1):
        return "observed" if result.returncode == 0 else "not_observed"
    if result.stderr or result.returncode:
        raise subprocess.CalledProcessError(result.returncode, argv)
    if pattern is None:
        return True
    values = re.findall(pattern, result.stdout.strip(), re.MULTILINE)
    if len(values) != 1:
        raise ValueError("unexpected_output")
    return values[0].decode("ascii")


def private_home(uid):
    home = os.getenv("HOS_HOME")
    if not home or not os.path.isabs(home) or ".." in home.split(os.sep):
        return False
    # lstat("link/") inspects the target. Drop trailing slashes and dots first.
    home = os.path.normpath(home)
    info = os.lstat(home)
    return (stat.S_ISDIR(info.st_mode) and info.st_uid == uid
            and stat.S_IMODE(info.st_mode) == 0o700
            and os.access(home, os.R_OK | os.W_OK | os.X_OK))


def collect(port):
    report = {"case": "T03", "status": "BLOCKED"}
    if sys.platform != "darwin":
        return dict(report, reason="macos_required")
    uid = os.getuid()
    if uid == 0 or os.geteuid() != uid:
        return dict(report, reason="test_user_required")
    if not port or not re.fullmatch(r"[0-9]{1,5}", port) or not 1 <= int(port) <= 65535:
        return dict(report, reason="test_port_required")

    checks = {}
    reasons = {}
    probes = {
        "architecture": lambda: command("/usr/bin/uname", "-m", pattern=rb"\A(arm64|x86_64)\Z"),
        "macos_version": lambda: command(
            "/usr/bin/sw_vers", "-productVersion", pattern=rb"\A([0-9]{1,2}(?:\.[0-9]{1,3}){1,2})\Z"
        ),
        "gui_domain": lambda: command("/bin/launchctl", "print", f"gui/{uid}"),
        "active_console": lambda: os.stat("/dev/console").st_uid == uid,
        "private_home": lambda: private_home(uid),
        "idle_sleep_minutes": lambda: int(command(
            "/usr/bin/pmset", "-g", pattern=rb"^[ \t]*sleep[ \t]+([0-9]{1,6})(?:[ \t]+\(.*\))?[ \t]*$"
        )),
        "tcp_listener": lambda: command(
            "/usr/sbin/lsof", "-nP", "-Fp", f"-iTCP:{int(port)}", "-sTCP:LISTEN"
        ),
    }
    for name, probe in probes.items():
        checks[name] = None
        try:
            checks[name] = probe()
        except FileNotFoundError:
            reasons[name] = "missing"
        except PermissionError:
            reasons[name] = "permission_denied"
        except subprocess.TimeoutExpired:
            reasons[name] = "timeout"
        except subprocess.CalledProcessError:
            reasons[name] = "command_failed"
        except OSError:
            reasons[name] = "os_error"
        except ValueError:
            reasons[name] = "unexpected_output"

    if checks["active_console"] is False:
        reasons["active_console"] = "not_console_owner"
    if checks["private_home"] is False:
        reasons["private_home"] = "private_home_required"
    if checks["tcp_listener"] == "observed":
        reasons["tcp_listener"] = "listener_observed"
    report.update(checks=checks, reasons=reasons, manual=["desktop", "tcc", "login_keychain"])
    if not reasons:
        report["status"] = "RECORDED"
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", help="one authorized test TCP port (1-65535)")
    report = collect(parser.parse_args().port)
    print(json.dumps(report, indent=2))
    return 0 if report["status"] == "RECORDED" else 1


if __name__ == "__main__":
    raise SystemExit(main())
