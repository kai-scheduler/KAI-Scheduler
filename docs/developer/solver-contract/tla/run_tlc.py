#!/usr/bin/env python3
# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0

"""Run the pinned TLC suite; a wrong/error-only negative result is a failure."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import time


TLC_SHA256 = "936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88"
COMPLETE = "Model checking completed. No error has been found."


def classify(case, returncode, output):
    """Require completed exploration or a counterexample to the exact obligation."""
    count = re.search(r"([\d,]+) states generated, ([\d,]+) distinct states found", output)
    counts = {"generated": 0, "distinct": 0}
    if count:
        counts = dict(zip(counts, (int(v.replace(",", "")) for v in count.groups())))
    if re.search(r"Parsing or semantic analysis failed|Semantic errors:|Lexical error|Parse Error|\*\*\* Errors|Exception|OutOfMemory|Error: TLC threw|Error: Evaluating", output):
        return False, "parser, evaluator, or runtime error", counts
    if case["kind"] == "positive":
        passed = returncode == 0 and COMPLETE in output and counts["distinct"] > 0
        return passed, "completed" if passed else "positive exploration did not complete", counts
    expected = case.get("invariant")
    if not expected:
        return False, "negative/witness case lacks an expected invariant", counts
    violated = re.findall(r"Invariant\s+(\w+)\s+is violated", output)
    trace = re.search(r"State\s+\d+:", output) is not None
    passed = returncode == 12 and violated == [expected] and trace and counts["distinct"] > 0
    return passed, "expected counterexample" if passed else f"expected {expected}, observed {violated}, exit={returncode}, trace={trace}", counts


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--jar", default=os.environ.get("TLA2TOOLS_JAR"), help="official tla2tools.jar release v1.7.4")
    parser.add_argument("--java", default=os.environ.get("JAVA", "java"))
    parser.add_argument("--output", type=Path, required=True, help="directory for logs and results.json")
    parser.add_argument("--case", action="append", help="case name to run; repeatable")
    parser.add_argument("--timeout", type=int, default=90, help="seconds per case")
    args = parser.parse_args()
    if not args.jar:
        parser.error("supply --jar or TLA2TOOLS_JAR; see README.md for the pinned download")
    jar = Path(args.jar).expanduser().resolve()
    if not jar.is_file():
        parser.error(f"jar does not exist: {jar}")
    digest = hashlib.sha256(jar.read_bytes()).hexdigest()
    if digest != TLC_SHA256:
        parser.error(f"TLC jar checksum mismatch: {digest}")
    root = Path(__file__).resolve().parent
    def input_hashes():
        paths = sorted(set(root.glob("*.tla")) | set(root.glob("*.cfg")) | {root / "suite.json", Path(__file__).resolve()})
        return {path.name: hashlib.sha256(path.read_bytes()).hexdigest() for path in paths}
    original_hashes = input_hashes()
    suite = json.loads((root / "suite.json").read_text())
    cases = suite["cases"] if isinstance(suite, dict) else suite
    names = [case["name"] for case in cases]
    if len(names) != len(set(names)):
        parser.error("duplicate case names")
    if args.case:
        unknown = set(args.case) - set(names)
        if unknown:
            parser.error(f"unknown cases: {sorted(unknown)}")
        cases = [case for case in cases if case["name"] in args.case]
    args.output.mkdir(parents=True, exist_ok=True)
    results = []
    try:
        version = subprocess.run([args.java, "-version"], capture_output=True, text=True, check=True).stderr.strip()
    except (OSError, subprocess.CalledProcessError) as error:
        parser.error(f"Java is not usable: {error}")
    for case in cases:
        if not re.fullmatch(r"[A-Za-z0-9_-]+", case["name"]):
            parser.error(f"invalid case name {case['name']!r}")
        if case["kind"] not in ("positive", "mutation", "witness"):
            parser.error(f"unknown kind {case['kind']!r}")
        config = (root / case["config"]).resolve()
        module = (root / (case.get("module", "SolverContract") + ".tla")).resolve()
        if not config.is_relative_to(root) or not module.is_relative_to(root):
            parser.error("case paths must stay inside the model directory")
        if not config.is_file() or not module.is_file():
            parser.error(f"missing input for {case['name']}")
        started = time.monotonic()
        with tempfile.TemporaryDirectory(prefix="kai-tlc-") as meta:
            # SANY extracts standard modules with fixed filenames. Independent
            # concurrent JVMs must not delete one another's temporary modules.
            java_tmp = Path(meta) / "java"
            java_tmp.mkdir()
            command = [args.java, "-XX:+UseParallelGC", "-Xmx1g", f"-Djava.io.tmpdir={java_tmp}", "-cp", str(jar), "tlc2.TLC",
                       "-workers", "1", "-cleanup", "-metadir", str(Path(meta) / "states"), "-config", str(config), str(module)]
            try:
                process = subprocess.run(command, cwd=root, capture_output=True, text=True, timeout=args.timeout)
                output = process.stdout + process.stderr
                passed, detail, counts = classify(case, process.returncode, output)
                code = process.returncode
            except subprocess.TimeoutExpired as error:
                parts = [error.stdout or b"", error.stderr or b""]
                output = "".join(part.decode(errors="replace") if isinstance(part, bytes) else part for part in parts)
                passed, detail, counts, code = False, "timeout (incomplete exploration)", {}, None
        log = case["name"] + ".log"
        (args.output / log).write_text(output)
        result = {**case, "passed": passed, "detail": detail, "exit_code": code,
                  "states": counts, "seconds": round(time.monotonic() - started, 3), "log": log}
        results.append(result)
        print(f"{'PASS' if passed else 'FAIL'} {case['name']} ({case['kind']}): {detail}; {counts}", flush=True)
    unchanged = original_hashes == input_hashes()
    if not unchanged:
        print("FAIL model/config/runner inputs changed during the suite; rerun a stable snapshot", flush=True)
    report = {"tlc_release": "v1.7.4", "tlc_sha256": digest, "java": version,
              "baseline": "80fdef6373cedf3cec052b2942b8da82bce576db", "cases": results,
              "input_sha256": original_hashes, "inputs_unchanged": unchanged,
              "all_passed": unchanged and bool(results) and all(result["passed"] for result in results)}
    (args.output / "results.json").write_text(json.dumps(report, indent=2) + "\n")
    return 0 if report["all_passed"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
