"""Bounded POSIX process fixtures. Wait for JSON events before sending signals."""
import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import signal
import subprocess
import sys

MODES = ("normal", "crash", "delay", "spawn", "slow-stop", "ignore-term", "flood")


def emit(event, message=None, **details):
    row = dict(at=datetime.now(timezone.utc).isoformat().replace("+00:00", "Z"),
               level="error" if event == "crash" else "info", event=event,
               message=message or event, pid=os.getpid(), ppid=os.getppid(),
               runId=os.environ.get("HOS_RUN_ID", "a04"), **details)
    sys.stdout.write(json.dumps(row) + "\n")
    sys.stdout.flush()


def worker(mode, timeout):
    # Block before announcing readiness so the controller cannot race sigwait().
    signals = {signal.SIGTERM, signal.SIGUSR1, signal.SIGALRM}
    signal.pthread_sigmask(signal.SIG_BLOCK, signals)
    signal.alarm(timeout)
    child = None
    try:
        if mode == "spawn":
            # The child's only input is a pipe held by this parent. EOF also
            # releases it if the controller kills the parent without cleanup.
            child = subprocess.Popen([sys.executable, str(Path(__file__).resolve()), "--child"],
                                     stdin=subprocess.PIPE)
        state = "waiting" if mode == "delay" else "ready"
        emit(state, child=child.pid if child else None)
        while True:
            signum = signal.sigwait(signals)
            if signum == signal.SIGALRM:
                emit("timeout")
                return 6
            if signum == signal.SIGUSR1:
                if state == "stopping":
                    break
                if state == "waiting":
                    state = "ready"
                    emit(state)
            elif mode == "ignore-term":
                emit("ignored")
            elif mode == "slow-stop":
                state = "stopping"
                emit(state)
            else:
                break
    finally:
        if child:
            child.stdin.close()
            try:
                child.wait(timeout=5)
            except subprocess.TimeoutExpired:
                child.kill()
                child.wait()
            emit("reaped", child=child.pid, code=child.returncode)
    emit("stopped")
    return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=MODES, nargs="?")
    parser.add_argument("--timeout", type=int, default=30, help="maximum lifetime in seconds")
    parser.add_argument("--child", action="store_true", help=argparse.SUPPRESS)
    args = parser.parse_args()
    if args.child:
        emit("ready")
        sys.stdin.buffer.read(1)
        return 0
    if not args.mode or not 1 <= args.timeout <= 86400:
        parser.error("choose a mode and a timeout between 1 and 86400 seconds")
    if args.mode == "crash":
        emit("crash")
        os._exit(8)
    if args.mode == "flood":
        for index in range(64):
            emit("burst", "x" * 8192, index=index)
        return 0
    if os.name != "posix":
        parser.error("worker modes require POSIX signals")
    return worker(args.mode, args.timeout)


if __name__ == "__main__":
    sys.exit(main())
