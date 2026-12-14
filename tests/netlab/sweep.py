"""Validate and summarize the three-block randomized NAT experiment."""

import argparse
import csv
import json
import statistics
from pathlib import Path

from run import summary

LIMITS = (256, 384, 512)


def collect(folder, jobs, trials):
    """Check the design against the requested sizes, including missing files."""
    build = None
    results = {limit: [] for limit in LIMITS}
    for block in range(len(LIMITS)):
        for slot in range(jobs):
            limit = LIMITS[(slot + block) % len(LIMITS)]
            file = folder / str(limit) / f"b{block}-s{slot}.jsonl"
            records = [json.loads(line) for line in file.read_text().splitlines()]
            if len(records) != trials + 2:
                raise ValueError(f"incomplete report in {file}")
            header, *rows, end = records
            if build is None:
                build = header["build"]
            if (header["build"], header["slot"], header["limit"]) != (
                build,
                slot,
                limit,
            ):
                raise ValueError(f"wrong build, slot or limit in {file}")
            if end.get("summary", {}).get("trials") != trials:
                raise ValueError(f"missing summary in {file}")
            for trial, row in enumerate(rows, 1):
                if row["profile"] != "random" or row["trial"] != trial:
                    raise ValueError(f"unexpected profile or trial in {file}")
                if (
                    "failure" not in row
                    and not 256 <= row["sockets_at_connect"] <= limit
                ):
                    raise ValueError(f"socket count out of bounds in {file}")
                results[limit].append(dict(block=block, slot=slot, limit=limit, **row))
    return build, results


def describe(rows):
    stats = summary(rows)
    ok = [row for row in rows if "failure" not in row]
    if ok:
        sockets = [row["sockets_at_connect"] for row in ok]
        stats.update(
            worst_ms=max(row["recovery_ms"] for row in ok),
            over_10s=sum(row["recovery_ms"] > 10000 for row in ok),
            mean_sockets=round(statistics.mean(sockets), 1),
            max_sockets=max(sockets),
            reached_limit=sum(row["sockets_at_connect"] == row["limit"] for row in ok),
        )
    return stats


def export(folder, results):
    fields = [
        "limit",
        "block",
        "slot",
        "trial",
        "failure",
        "first_ms",
        "recovery_ms",
        "sockets_at_connect",
        "retries",
        "reused",
        "tcp_ms",
        "http_ms",
        "lookup_ms",
        "negotiation_ms",
        "direct_ms",
    ]
    with (folder / "trials.csv").open("w", newline="") as out:
        writer = csv.DictWriter(out, fields, extrasaction="ignore", lineterminator="\n")
        writer.writeheader()
        for rows in results.values():
            for row in rows:
                # These three timings cover only the first successful fresh dial.
                first = next(iter(row.get("dials", [])), {})
                writer.writerow({**row, **first})


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("folder", type=Path)
    parser.add_argument("--jobs", type=int, choices=(3, 6, 9, 12), required=True)
    parser.add_argument("--trials", type=int, required=True)
    args = parser.parse_args()
    if args.trials < 1:
        parser.error("positive trial count required")
    build, results = collect(args.folder, args.jobs, args.trials)
    export(args.folder, results)
    for limit, rows in results.items():
        print(json.dumps(dict(build=build, limit=limit, **describe(rows))))


if __name__ == "__main__":
    main()
