"""Compare two completed lab runs. Percentages are changes in elapsed time."""

import argparse
import json
from pathlib import Path

from run import summary


def load(path):
    files = sorted(path.glob("*.jsonl")) if path.is_dir() else [path]
    if not files:
        raise ValueError(f"no reports in {path}")
    pooled = {}
    config = None
    for file in files:
        rows = [json.loads(line) for line in file.read_text().splitlines()]
        if not rows or "build" not in rows[0]:
            raise ValueError(f"missing build in {file}")
        # Original reports predate explicit limits. Growth then meant 512.
        limit = rows[0].get("limit", 512 if rows[0].get("growth") else 256)
        key = (rows[0]["build"], limit)
        groups = {r["profile"]: r["summary"]["trials"] for r in rows if "summary" in r}
        if not groups or {r["profile"] for r in rows if "trial" in r} != set(groups):
            raise ValueError(f"missing or incomplete summary in {file}")
        if config is not None and (config != key or pooled.keys() != groups.keys()):
            raise ValueError(f"mixed builds, growth settings or profiles in {path}")
        config = key
        for name, count in groups.items():
            trials = [r for r in rows if r.get("profile") == name and "trial" in r]
            if [r["trial"] for r in trials] != list(range(1, count + 1)):
                raise ValueError(f"incomplete trial sequence in {file}")
            pooled.setdefault(name, []).extend(trials)
    # Pool individual observations, never the workers' percentiles.
    build, limit = config
    label = f"{build} ({limit} sockets)"
    return label, {name: summary(rows) for name, rows in pooled.items()}


def delta(old, new, field, metric):
    if not old["passed"] or not new["passed"]:
        return "n/a"
    a, b = old[field][metric], new[field][metric]
    return f"{a:g} → {b:g} ms" + (f" ({(b / a - 1):+.1%})" if a else "")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("before", type=Path)
    parser.add_argument("after", type=Path)
    args = parser.parse_args()
    before, previous = load(args.before)
    after, current = load(args.after)
    if previous.keys() != current.keys():
        parser.error("run both builds with the same profiles")
    print(f"{before} → {after}  (positive time changes are slower)")
    for name, old in previous.items():
        new = current[name]
        print(
            f"{name}  passed {old['passed']}/{old['trials']} → {new['passed']}/{new['trials']}"
        )
        print(
            f"  within 5 s  {old['within_5s']}/{old['trials']} → {new['within_5s']}/{new['trials']}"
        )
        for field, metric in [
            ("recovery_ms", "median"),
            ("recovery_ms", "p95"),
            ("tcp_ms", "median"),
            ("http_ms", "median"),
        ]:
            print(f"  {field[:-3]} {metric}  {delta(old, new, field, metric)}")


if __name__ == "__main__":
    main()
