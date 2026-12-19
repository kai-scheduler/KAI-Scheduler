# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0

"""Negative checks must not pass because TLC failed for an unrelated reason."""

import unittest
from run_tlc import classify


class ClassifyTests(unittest.TestCase):
    counts = "20 states generated, 12 distinct states found, 0 states left on queue."
    good = "Model checking completed. No error has been found.\n" + counts
    bad = "Error: Invariant Ownership is violated.\nState 1: <Init>\n" + counts

    def test_completed_positive(self):
        self.assertTrue(classify({"kind": "positive"}, 0, self.good)[0])

    def test_positive_requires_completion(self):
        self.assertFalse(classify({"kind": "positive"}, 0, self.counts)[0])

    def test_expected_invariant_trace(self):
        for kind in ("mutation", "witness"):
            self.assertTrue(classify({"kind": kind, "invariant": "Ownership"}, 12, self.bad)[0])

    def test_wrong_invariant_is_failure(self):
        self.assertFalse(classify({"kind": "mutation", "invariant": "Accounting"}, 12, self.bad)[0])

    def test_tool_failure_is_not_counterexample(self):
        case = {"kind": "mutation", "invariant": "Ownership"}
        for code, output in [(1, "Semantic errors:"), (12, self.bad + "\nException"),
                             (1, self.bad), (12, self.bad.replace("State 1:", "no trace")),
                             (12, "Error: Invariant Ownership is violated.")]:
            self.assertFalse(classify(case, code, output)[0])

    def test_zero_states_are_not_positive(self):
        self.assertFalse(classify({"kind": "positive"}, 0, self.good.replace("12 distinct", "0 distinct"))[0])


if __name__ == "__main__":
    unittest.main()
