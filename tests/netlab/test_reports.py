"""Validate pooled measurements without a Docker host."""

import json
import tempfile
import unittest
from pathlib import Path

from compare import load
from sweep import LIMITS, collect, describe, export


def report(path, times, growth=False):
    rows = [{"build": "sample", "growth": growth}]
    for i, elapsed in enumerate(times):
        data = (
            {
                "first_ms": elapsed,
                "recovery_ms": elapsed,
                "tcp_ms": 2,
                "http_ms": 3,
                "retries": 0,
            }
            if elapsed is not None
            else {"failure": "timeout"}
        )
        rows.append(dict(profile="random", trial=i + 1, **data))
    rows.append({"profile": "random", "summary": {"trials": len(times)}})
    path.write_text("".join(json.dumps(row) + "\n" for row in rows))


class ReportTests(unittest.TestCase):
    def test_pool_trials(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            report(folder / "0.jsonl", [100, 300, 5000])
            report(folder / "1.jsonl", [None, 6000, 8000])
            _, profiles = load(folder)
            random = profiles["random"]
            self.assertEqual(random["trials"], 6)
            self.assertEqual(random["passed"], 5)
            self.assertEqual(random["within_5s"], 3)
            self.assertEqual(random["recovery_ms"], {"median": 5000, "p95": 8000})
            self.assertEqual(random["failures"], {"timeout": 1})

    def test_reject_mixed_or_partial_runs(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            report(folder / "0.jsonl", [200])
            other = folder / "1.jsonl"
            report(other, [300], growth=True)
            with self.assertRaises(ValueError):
                load(folder)
            report(other, [300])
            other.write_text(other.read_text().splitlines()[0])
            with self.assertRaises(ValueError):
                load(folder)

    def test_sweep_is_balanced_and_counts_timeouts(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            for block in range(3):
                for slot in range(3):
                    limit = LIMITS[(slot + block) % 3]
                    file = folder / str(limit) / f"b{block}-s{slot}.jsonl"
                    file.parent.mkdir(exist_ok=True)
                    report(file, [4000, 11000, None])
                    rows = list(map(json.loads, file.read_text().splitlines()))
                    rows[0].update(slot=slot, limit=limit, growth=limit > 256)
                    rows[1]["sockets_at_connect"] = 256
                    rows[2]["sockets_at_connect"] = limit
                    file.write_text("".join(json.dumps(r) + "\n" for r in rows))
            _, results = collect(folder, 3, 3)
            stats = describe(results[384])
            self.assertEqual(stats["trials"], 9)
            self.assertEqual(stats["passed"], 6)
            self.assertEqual(stats["within_5s"], 3)
            self.assertEqual(stats["over_10s"], 3)
            self.assertEqual(stats["reached_limit"], 3)
            self.assertEqual(stats["mean_sockets"], 320)
            export(folder, results)
            self.assertEqual(len((folder / "trials.csv").read_text().splitlines()), 28)
            rows[0]["limit"] = 512
            file.write_text("".join(json.dumps(r) + "\n" for r in rows))
            with self.assertRaises(ValueError):
                collect(folder, 3, 3)
            rows[0]["limit"] = limit
            rows[2]["sockets_at_connect"] = limit + 1
            file.write_text("".join(json.dumps(r) + "\n" for r in rows))
            with self.assertRaises(ValueError):
                collect(folder, 3, 3)
            file.write_text("")
            with self.assertRaises(ValueError):
                collect(folder, 3, 3)


if __name__ == "__main__":
    unittest.main()
