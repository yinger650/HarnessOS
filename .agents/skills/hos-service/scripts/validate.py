"""Validate in-memory data only. Never execute an imported manifest."""
import argparse
import json
from pathlib import Path
import yaml
from jsonschema import Draft202012Validator

REF = Path(__file__).resolve().parents[1] / "references"
SCHEMAS = {k: json.loads((REF / (k + ".schema.json")).read_text())
           for k in ("service", "onepage")}


def unique(pairs):
    out = {}
    for key, value in pairs:
        if not isinstance(key, str) or key in out:
            raise ValueError("duplicate or non-string key")
        out[key] = value
    return out


def load(raw, is_yaml=False):
    if len(raw.encode()) > 65536:
        raise ValueError("64 KiB limit")
    if not is_yaml:
        return json.loads(raw, object_pairs_hook=unique,
                          parse_constant=lambda _: (_ for _ in ()).throw(ValueError("invalid number")))
    for tok in yaml.scan(raw):
        if isinstance(tok, (yaml.tokens.AliasToken, yaml.tokens.AnchorToken, yaml.tokens.TagToken)):
            raise ValueError("unsupported YAML feature")

    class Loader(yaml.SafeLoader):
        pass

    Loader.add_constructor("tag:yaml.org,2002:map",
                           lambda loader, node: unique(loader.construct_pairs(node, deep=True)))
    return yaml.load(raw, Loader=Loader)


def check(manifest, snapshot=None):
    errors = []
    for key, data in [('service', manifest), ('onepage', snapshot)]:
        if key == 'onepage' and data is None:
            continue
        validator = Draft202012Validator(SCHEMAS[key])
        if key == 'service' and isinstance(data, dict):
            for branch in SCHEMAS[key]['oneOf']:
                if data.get('kind') == branch['properties']['kind']['const']:
                    validator = Draft202012Validator(branch)
        for err in validator.iter_errors(data):
            errors.append(f'{key}{err.json_path}: {err.validator}')
    if not errors and snapshot is not None:
        if manifest.get("profile") != "ai" or snapshot["serviceId"] != manifest["id"]:
            errors.append("AI profile or serviceId mismatch")
    return {"valid": not errors, "errors": errors[:10],
            "scope": "manifest + page" if snapshot is not None else "manifest"}


def validate(manifest_yaml, snapshot_json=None):
    try:
        manifest = load(manifest_yaml, True)
        page = None
        if snapshot_json is not None:
            page = load(snapshot_json)
            if not isinstance(page, dict):
                raise ValueError("page must be object")
        return check(manifest, page)
    except (ValueError, TypeError, yaml.YAMLError, RecursionError, OverflowError) as exc:
        return {"valid": False, "errors": [type(exc).__name__ + ": check syntax, duplicate keys and size"]}


if __name__ == "__main__":
    p = argparse.ArgumentParser()
    p.add_argument('manifest', type=Path)
    p.add_argument('snapshot', type=Path, nargs='?')
    args = p.parse_args()
    result = validate(args.manifest.read_text(), args.snapshot.read_text() if args.snapshot else None)
    print(json.dumps(result, ensure_ascii=False))
    raise SystemExit(0 if result['valid'] else 1)
