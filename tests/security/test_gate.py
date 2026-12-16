"""The validation entry point must fail when any security scanner fails."""

import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[2]


class SecurityGateTests(unittest.TestCase):
    def run_gate(self, failure):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            shutil.copy(ROOT / "Makefile", root / "Makefile")
            for name in ("backend", "frontend", "e2e", "bin"):
                (root / name).mkdir()
            # Satisfy lint-e2e's install prerequisite. Without it, lint fails for
            # an unrelated reason and hides an ignored scanner failure.
            lockfile = root / "e2e" / "package-lock.json"
            lockfile.write_text("{}")
            stamp = root / "e2e" / "node_modules" / ".install-stamp"
            stamp.parent.mkdir()
            stamp.touch()
            os.utime(lockfile, (0, 0))
            # No real tools execute: distinguish all four scans by argv/cwd.
            stub = """#!/usr/bin/env python3
import json, os, pathlib, sys
name = pathlib.Path(sys.argv[0]).name
args = sys.argv[1:]
scan = ('govulncheck' if any('govulncheck@' in a for a in args) else
        'gosec' if any('gosec@' in a for a in args) else
        pathlib.Path.cwd().name if name == 'npm' and args[:1] == ['audit'] else 'other')
with open(os.environ['SCAN_LOG'], 'a') as output:
    output.write(json.dumps({'scan': scan, 'args': args}) + '\\n')
sys.exit(7 if scan == os.environ['FAIL_SCAN'] else 0)
"""
            for name in ("go", "npm"):
                path = root / "bin" / name
                path.write_text(stub)
                path.chmod(0o755)
            log = root / "scans.jsonl"
            env = dict(os.environ, PATH=f"{root / 'bin'}:{os.environ['PATH']}",
                       SCAN_LOG=str(log), FAIL_SCAN=failure)
            env.pop("ANDROID_HOME", None)
            result = subprocess.run(
                ["make", "-s", "-j1", "lint"], cwd=root, env=env,
                capture_output=True, text=True, timeout=15,
            )
            calls = [json.loads(line) for line in log.read_text().splitlines()]
            return result, calls

    def test_lint_passes_when_every_scanner_passes(self):
        # Control: proves that a nonzero exit below comes from the scanner alone.
        result, calls = self.run_gate("")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("other", [call["scan"] for call in calls])

    def test_each_scanner_failure_blocks_lint(self):
        for scanner in ("govulncheck", "gosec", "frontend", "e2e"):
            with self.subTest(scanner=scanner):
                result, calls = self.run_gate(scanner)
                self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertIn(scanner, [call["scan"] for call in calls])
                self.assertNotIn("other", [call["scan"] for call in calls])

    def test_both_go_scans_keep_fts5_and_both_audits_omit_dev(self):
        _, calls = self.run_gate("")
        calls = [call for call in calls if call["scan"] != "other"]
        self.assertEqual([call["scan"] for call in calls],
                         ["govulncheck", "gosec", "frontend", "e2e"])
        for call in calls[:2]:
            self.assertEqual(call["args"][-3:], ["-tags", "sqlite_fts5", "./..."])
        for call in calls[2:]:
            self.assertEqual(call["args"], ["audit", "--omit=dev"])


if __name__ == "__main__":
    unittest.main()
