#!/usr/bin/env python3
# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0
"""Unit tests for audit.py. No cluster needed: python3 scripts/test_audit.py"""
import importlib.util
import os
import unittest

_spec = importlib.util.spec_from_file_location("audit", os.path.join(os.path.dirname(os.path.abspath(__file__)), "audit.py"))
audit = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(audit)

GPU = "nvidia.com/gpu"


def queue(name, parent=None, quota=0, limit=-1, alloc=None, req=None, nonpreempt=None, status_none=False):
    gpu = {}
    if quota is not None:
        gpu["quota"] = quota
    if limit is not None:
        gpu["limit"] = limit
    spec = {"resources": {"gpu": gpu}}
    if parent:
        spec["parentQueue"] = parent
    status = {}
    for key, val in (("allocated", alloc), ("requested", req), ("allocatedNonPreemptible", nonpreempt)):
        if val is not None:
            status[key] = {GPU: val}
    return {"metadata": {"name": name}, "spec": spec, "status": None if status_none else status}


def podgroup(name, queue_name, *reasons):
    conds = [{"reasons": [{"reason": r, "message": m} for r, m in reasons]}] if reasons else []
    return {"metadata": {"namespace": "ns", "name": name}, "spec": {"queue": queue_name},
            "status": {"schedulingConditions": conds}}


CAPACITY = ("PodSchedulingErrors", "no nodes with enough resources were found: 5 node(s) didn't have enough resources: GPUs")
NODE_FIT = ("PodSchedulingErrors", "The pod requires GPU: 9. Max GPU resources available in a single node is 8")
OVER_QUOTA = ("NonPreemptibleOverQuota", "Non-preemptible workload is over quota")
# Verbatim from stock KAI v0.18.2 (Kind): a 1-GPU pod pending with one GPU free.
AFFINITY = ("PodSchedulingErrors", "no nodes with enough resources were found: 1 node(s) didn't match Pod's node affinity/selector.")
# Verbatim from KAI's TestFitErrorsAggregatesNodeReasons (pkg/scheduler/api/common_info/pod_errors_test.go).
AFFINITY_AND_GPU = ("PodSchedulingErrors", "no nodes with enough resources were found: 1 node(s) didn't match Pod's node "
                    "affinity/selector. \n2 node(s) didn't have enough resources: GPUs.")


def run(items, podgroups=None, usage=None, fair=None, usage_in_gpus=False):
    return audit.audit(audit.build(items), podgroups, usage, fair, usage_in_gpus)


class QuantityTests(unittest.TestCase):
    def test_milli_and_plain(self):
        self.assertAlmostEqual(audit.quantity("300m"), 0.3)
        self.assertEqual(audit.quantity("4"), 4.0)
        self.assertEqual(audit.quantity(8), 8.0)
        self.assertIsNone(audit.quantity(None))

    def test_status_key_is_resource_name_with_gpu_fallback(self):
        self.assertEqual(audit.gpu({GPU: "6"}), 6.0)
        self.assertEqual(audit.gpu({"gpu": "2"}), 2.0)
        self.assertIsNone(audit.gpu(None))

    def test_null_status_means_zero(self):
        q = audit.build([queue("a", quota=2, status_none=True)])["a"]
        self.assertEqual((q["alloc"], q["req"]), (0.0, 0.0))


class PairTests(unittest.TestCase):
    def sibling_items(self):
        return [queue("org", quota=40, alloc=32, req=40),
                queue("borrower", "org", quota=2, alloc=32, req=32),
                queue("starved", "org", quota=20, alloc=0, req=8)]

    def test_generic_gpu_shortage_pairs_siblings_but_does_not_confirm(self):
        # The verdict proves GPUs are short, not that this borrower holds GPUs the pod could use.
        r = run(self.sibling_items(), [podgroup("p", "starved", CAPACITY)])
        (pair,) = r["pairs"]
        self.assertEqual((pair["starved"], pair["borrowing"], pair["shared_ancestor"]), ("starved", "borrower", "org"))
        self.assertEqual(pair["delta"], 8)
        self.assertEqual(pair["confirmation"], "unconfirmed")
        self.assertIn("not which queue holds them", pair["why"])
        self.assertEqual(r["borrowing_unpaired"], {"borrower": 22})

    def test_typed_queue_reason_wins_over_node_fit_and_blocks_pair(self):
        r = run(self.sibling_items(), [podgroup("p", "starved", OVER_QUOTA, NODE_FIT)])
        self.assertEqual(r["pairs"], [])
        self.assertEqual(r["starved"][0]["confirmation"], "blocked")
        self.assertIn("NonPreemptibleOverQuota", r["starved"][0]["why"])
        self.assertIn("PodSchedulingErrors", r["starved"][0]["why"])

    def test_typed_queue_reason_overrides_capacity_looking_error(self):
        # Capacity message alone would confirm the pair; the typed queue rule must win.
        r = run(self.sibling_items(), [podgroup("p", "starved", OVER_QUOTA, CAPACITY)])
        self.assertEqual(r["pairs"], [])
        self.assertEqual(r["starved"][0]["confirmation"], "blocked")
        self.assertTrue(r["starved"][0]["why"].startswith("PodGroup verdict: NonPreemptibleOverQuota"))

    def test_node_fit_alone_blocks_pair(self):
        r = run(self.sibling_items(), [podgroup("p", "starved", NODE_FIT)])
        self.assertEqual(r["pairs"], [])
        self.assertIn("does not fit any node", r["starved"][0]["why"])

    def affinity_items(self):
        # Kind repro: 1 GPU free, a 1-GPU pod pending, and a sibling borrowing over its quota.
        return [queue("org", quota=4, alloc=3, req=4),
                queue("audit-batch", "org", quota=1, alloc=3, req=3),
                queue("audit-affinity", "org", quota=2, alloc=0, req=1)]

    def test_affinity_only_verdict_is_not_paired(self):
        r = run(self.affinity_items(), [podgroup("p", "audit-affinity", AFFINITY)])
        self.assertEqual(r["pairs"], [])
        (s,) = r["starved"]
        self.assertEqual((s["queue"], s["confirmation"]), ("audit-affinity", "blocked"))
        self.assertIn("node affinity/selector", s["why"])

    def test_mixed_affinity_and_gpu_shortage_is_unconfirmed_candidate(self):
        r = run(self.affinity_items(), [podgroup("p", "audit-affinity", AFFINITY_AND_GPU)])
        (pair,) = r["pairs"]
        self.assertEqual((pair["starved"], pair["borrowing"]), ("audit-affinity", "audit-batch"))
        self.assertEqual(pair["confirmation"], "unconfirmed")
        self.assertIn("affinity", pair["why"])

    def test_no_podgroups_is_unconfirmed_not_confirmed(self):
        r = run(self.sibling_items())
        self.assertEqual(r["pairs"][0]["confirmation"], "unconfirmed")

    def test_cross_root_pair_is_never_confirmed(self):
        items = [queue("borrower", quota=2, alloc=10, req=10), queue("starved", quota=4, alloc=0, req=6)]
        r = run(items, [podgroup("p", "starved", CAPACITY)])
        (pair,) = r["pairs"]
        self.assertIsNone(pair["shared_ancestor"])
        self.assertEqual(pair["confirmation"], "unconfirmed")

    def test_nearest_borrower_is_preferred(self):
        items = [queue("a", quota=2, alloc=6, req=6),                       # far borrower, bigger
                 queue("org", quota=20), queue("near", "org", quota=2, alloc=4, req=4),
                 queue("starved", "org", quota=4, alloc=0, req=4)]
        r = run(items, [podgroup("p", "starved", CAPACITY)])
        self.assertEqual(r["pairs"][0]["borrowing"], "near")

    def test_queue_both_borrowing_and_below_fair_share_is_not_paired_with_itself(self):
        # quota 4, allocated 6, demand 10, fair share 9: borrowing 2 over quota and 3 below fair share.
        r = run([queue("batch", quota=4, alloc=6, req=10)], fair={"batch": 9})
        self.assertEqual(r["pairs"], [])
        (b,) = r["borrowing"]
        self.assertEqual((b["queue"], b["delta"]), ("batch", 2))
        (s,) = r["starved"]
        self.assertEqual((s["queue"], s["tier"], s["delta"], s["unpaired"]), ("batch", "fair-share", 3, 3))
        self.assertEqual(r["borrowing_unpaired"], {"batch": 2})

    def test_self_is_skipped_but_a_real_borrower_is_still_paired(self):
        # other borrows less (1) than batch (2): on a distance tie the larger borrower is tried first,
        # so without the exclusion batch would be paired with itself before other.
        items = [queue("org", quota=10),
                 queue("batch", "org", quota=4, alloc=6, req=10),
                 queue("other", "org", quota=2, alloc=3, req=3)]
        r = run(items, fair={"batch": 9})
        (pair,) = r["pairs"]
        self.assertEqual((pair["starved"], pair["borrowing"], pair["delta"]), ("batch", "other", 1))
        self.assertEqual(r["borrowing_unpaired"], {"batch": 2})
        self.assertEqual(r["starved"][0]["unpaired"], 2)

    def test_idle_queue_without_demand_is_not_starved(self):
        r = run([queue("q", quota=8, alloc=0, req=0)])
        self.assertEqual(r["starved"], [])

    def test_fair_share_tier_only_with_fair_input(self):
        items = [queue("q", quota=2, alloc=4, req=8)]
        self.assertEqual(run(items)["starved"], [])
        r = run(items, fair={"q": 6})
        self.assertEqual((r["starved"][0]["tier"], r["starved"][0]["delta"]), ("fair-share", 2))


class UnlimitedAndLimitTests(unittest.TestCase):
    def test_unlimited_quota_is_never_borrowing_starved_or_paired(self):
        items = [queue("free", quota=-1, alloc=6, req=20), queue("starved", quota=4, alloc=0, req=4)]
        r = run(items, [podgroup("p", "starved", CAPACITY)])
        self.assertEqual([u["queue"] for u in r["unbounded"]], ["free"])
        self.assertEqual(r["borrowing"], [])
        self.assertEqual(r["pairs"], [])

    def test_unset_limit_with_demand_is_misconfiguration_not_starvation(self):
        r = run([queue("q", quota=4, limit=None, alloc=0, req=4)])
        self.assertEqual(r["misconfigured"][0]["limit"], "unset")
        self.assertEqual(r["starved"], [])

    def test_zero_limit_is_misconfigured_but_minus_one_is_not(self):
        self.assertEqual(run([queue("q", quota=4, limit=0, req=4)])["misconfigured"][0]["limit"], "0")
        self.assertEqual(run([queue("q", quota=4, limit=-1, req=4)])["misconfigured"], [])

    def test_at_limit_is_blocked_by_cap_not_starved(self):
        r = run([queue("q", quota=8, limit=8, alloc=8, req=12)])
        self.assertEqual(r["at_limit"][0]["queue"], "q")
        self.assertEqual(r["starved"], [])

    def test_request_above_limit_with_room_left_is_not_at_limit(self):
        r = run([queue("q", quota=4, limit=4, alloc=0, req=6)])
        self.assertEqual(r["at_limit"], [])
        self.assertEqual(r["starved"][0]["delta"], 4)


class IdleAndBorrowTests(unittest.TestCase):
    def test_idle_instantaneous_then_window(self):
        items = [queue("q", quota=9, alloc="300m", req="300m")]
        (x,) = run(items)["idle"]
        self.assertEqual(x["basis"], "instantaneous")
        self.assertAlmostEqual(x["idle_gpus"], 8.7)
        (x,) = run(items, usage={"q": 0.3}, usage_in_gpus=True)["idle"]
        self.assertEqual(x["basis"], "window")

    def test_usage_of_unknown_units_is_not_used_as_gpus(self):
        # queue_gpu_usage can be cost units. Dividing it by GPU quota would invent an idle-GPU figure.
        items = [queue("q", quota=9, alloc=5, req=5)]
        r = run(items, usage={"q": 0.3})  # units not declared
        self.assertEqual(r["idle"], [])  # allocation says 5/9 busy: not idle, whatever the cost series says
        self.assertTrue(r["usage_ignored"])
        (x,) = run([queue("q", quota=9, alloc="300m", req="300m")], usage={"q": 40})["idle"]
        self.assertEqual((x["basis"], x["idle_gpus"] > 8), ("instantaneous", True))

    def test_declared_gpu_usage_is_not_flagged_as_ignored(self):
        items = [queue("q", quota=9, alloc="300m", req="300m")]
        self.assertFalse(run(items, usage={"q": 0.3}, usage_in_gpus=True)["usage_ignored"])
        self.assertFalse(run(items)["usage_ignored"])  # nothing supplied, nothing ignored

    def test_pending_demand_or_high_use_is_not_idle(self):
        self.assertEqual(run([queue("q", quota=8, alloc=0, req=2)])["idle"], [])
        self.assertEqual(run([queue("q", quota=8, alloc=4, req=4)])["idle"], [])

    def test_small_quota_is_not_idle_candidate(self):
        self.assertEqual(run([queue("q", quota="500m", alloc=0, req=0)])["idle"], [])

    def test_non_preemptible_borrowing_is_reported(self):
        (b,) = run([queue("b", quota=2, alloc=6, req=6, nonpreempt=2)])["borrowing"]
        self.assertEqual((b["delta"], b["non_preemptible"]), (4, 2))


class HierarchyTests(unittest.TestCase):
    def test_orphan_is_reported_and_excluded_from_findings(self):
        r = run([queue("lost", "ghost", quota=2, alloc=0, req=0)])
        self.assertTrue(any("orphan: lost" in h for h in r["hierarchy"]))
        self.assertEqual(r["idle"], [])

    def test_over_committed_parent(self):
        items = [queue("org", quota=4), queue("a", "org", quota=3), queue("b", "org", quota=3)]
        self.assertTrue(any("over-committed parent: org" in h for h in run(items)["hierarchy"]))

    def test_over_committed_parent_reports_numbers_without_blaming_the_webhook(self):
        # KAI admits an oversubscribing child and only warns, so this is a supported setup.
        items = [queue("org", quota=4), queue("a", "org", quota=3), queue("b", "org", quota=3)]
        (finding,) = [h for h in run(items)["hierarchy"] if "over-committed parent" in h]
        self.assertIn("children 6", finding)
        self.assertNotIn("webhook", finding.lower())
        self.assertNotIn("bypass", finding.lower())

    def test_unlimited_child_under_finite_parent(self):
        items = [queue("org", quota=10), queue("a", "org", quota=-1)]
        self.assertTrue(any("over-committed" in h and "unlimited" in h for h in run(items)["hierarchy"]))

    def test_unlimited_parent_never_over_committed(self):
        items = [queue("org", quota=-1), queue("a", "org", quota=5)]
        self.assertEqual(run(items)["hierarchy"], [])

    def test_job_on_non_leaf_and_unknown_queue(self):
        items = [queue("org", quota=4), queue("a", "org", quota=2)]
        r = run(items, [podgroup("on-parent", "org"), podgroup("nowhere", "nope"), podgroup("ok", "a")])
        text = " | ".join(r["hierarchy"])
        self.assertIn("non-leaf queue: podgroup ns/on-parent", text)
        self.assertIn("unknown queue: podgroup ns/nowhere", text)
        self.assertNotIn("ns/ok", text)

    def test_clean_hierarchy_reports_nothing_and_says_podgroups_checked(self):
        r = run([queue("org", quota=4), queue("a", "org", quota=2)], [])
        self.assertEqual(r["hierarchy"], [])
        self.assertTrue(r["podgroups_checked"])
        self.assertFalse(run([queue("a", quota=2)])["podgroups_checked"])


class IssueExampleTest(unittest.TestCase):
    def test_issue_2057_example(self):
        """team-a starved (4 of 16) while batch borrows 18; archive holds 9 GPUs at ~3%."""
        items = [queue("org", quota=40), queue("team-a", "org", quota=16, alloc=4, req=16),
                 queue("batch", "org", quota=4, alloc=22, req=30),
                 queue("archive", "org", quota=9, alloc="300m", req="300m")]
        r = run(items, [podgroup("p", "team-a", CAPACITY)])
        (pair,) = r["pairs"]
        self.assertEqual((pair["starved"], pair["borrowing"], pair["delta"]), ("team-a", "batch", 12))
        self.assertEqual(r["borrowing"][0]["delta"], 18)
        (idle,) = r["idle"]
        self.assertEqual(idle["queue"], "archive")
        self.assertLess(idle["utilisation"], 0.05)


if __name__ == "__main__":
    unittest.main()
