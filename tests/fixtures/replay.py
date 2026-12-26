"""Play recorded HOS inputs locally. No service, model, network or real clock."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import sys
from tempfile import NamedTemporaryFile

HERE = Path(__file__).resolve().parent
PAGES = ("normal", "empty", "error", "stale", "forbidden", "long")


def digest(sink, crash):
    sample = json.loads((HERE / "input.json").read_bytes())
    unique = {record["id"]: record for record in sample["records"]}
    rows = [unique[key] for key in sorted(unique)]
    payload = (json.dumps(rows, ensure_ascii=False, sort_keys=True, separators=(",", ":")) + "\n").encode()
    target = sink / "digest.json"
    # Install a complete file without replacing even a concurrently published result.
    with NamedTemporaryFile(dir=sink) as temporary:
        temporary.write(payload)
        temporary.flush()
        try:
            os.link(temporary.name, target)
        except FileExistsError:
            if target.is_symlink() or not target.is_file() or target.read_bytes() != payload:
                print("conflicting result, check the existing artifact", file=sys.stderr)
                return 3
    if crash:
        os._exit(8)
    print(json.dumps({
        "at": sample["clock"],
        "logicalKey": f"digest/{sample['clock'][:10]}/source-v1",
        "input": len(sample["records"]),
        "unique": len(unique),
        "sha256": hashlib.sha256(payload).hexdigest(),
    }))
    return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    page = commands.add_parser("page")
    page.add_argument("name", choices=PAGES)
    job = commands.add_parser("digest")
    job.add_argument("--sink", required=True, type=Path, help="existing isolated directory")
    job.add_argument("--crash-after-write", action="store_true")
    args = parser.parse_args()
    if args.command == "page":
        sys.stdout.buffer.write((HERE / "pages" / f"{args.name}.json").read_bytes())
        return 0
    if args.sink.is_symlink() or not args.sink.is_dir():
        parser.error("--sink needs an isolated directory")
    return digest(args.sink, args.crash_after_write)


if __name__ == "__main__":
    sys.exit(main())
