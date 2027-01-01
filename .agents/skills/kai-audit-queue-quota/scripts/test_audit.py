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


def run(items, podgroups=None, usage=None, fair=None, usage_in_gpus=False, placement=None):
    return audit.audit(audit.build(items), podgroups, usage, fair, usage_in_gpus, placement)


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


def node(name, labels=None, gpus=8, taints=None, unschedulable=False):
    spec = {"unschedulable": unschedulable}
    if taints:
        spec["taints"] = taints
    return {"metadata": {"name": name, "labels": labels or {}}, "spec": spec,
            "status": {"allocatable": {GPU: str(gpus)}}}


def pod(name, queue_name, node_name=None, gpus=1, phase="Running", selector=None, required=None,
        tolerations=None, podgroup_name=None, label=True):
    meta = {"namespace": "ns", "name": name, "labels": {"kai.scheduler/queue": queue_name} if label else {}}
    if podgroup_name:
        meta["annotations"] = {"pod-group-name": podgroup_name}
    spec = {"containers": [{"resources": {"requests": {GPU: str(gpus)}}}]}
    if node_name:
        spec["nodeName"] = node_name
    if selector:
        spec["nodeSelector"] = selector
    if required:
        spec["affinity"] = {"nodeAffinity": {"requiredDuringSchedulingIgnoredDuringExecution": {"nodeSelectorTerms": required}}}
    if tolerations:
        spec["tolerations"] = tolerations
    return {"metadata": meta, "spec": spec, "status": {"phase": phase}}


def terms(*exprs):
    return [{"matchExpressions": [{"key": k, "operator": op, "values": v} for k, op, v in exprs]}]


class PlacementTests(unittest.TestCase):
    """A pair is confirmed only when the borrower runs GPUs on a node the pending pod may use."""

    def items(self):
        return [queue("org", quota=40, alloc=32, req=40),
                queue("borrower", "org", quota=2, alloc=32, req=32),
                queue("starved", "org", quota=20, alloc=0, req=8)]

    def pair(self, placement, verdict=CAPACITY, items=None, podgroups="default"):
        pgs = [podgroup("p", "starved", verdict)] if podgroups == "default" else podgroups
        r = run(items or self.items(), pgs, placement=placement)
        (pair,) = r["pairs"]
        return pair

    def test_confirmed_when_borrower_holds_gpus_on_a_node_the_pod_may_use(self):
        placement = {"nodes": [node("node-a", {"pool": "a100"}), node("node-b", {"pool": "t4"})],
                     "pods": [pod("pending", "starved", phase="Pending", gpus=2, selector={"pool": "a100"}),
                              pod("run-1", "borrower", "node-a", gpus=4),
                              pod("run-2", "borrower", "node-b", gpus=4)]}
        p = self.pair(placement)
        self.assertEqual(p["confirmation"], "confirmed")
        self.assertIn("node-a", p["why"])
        self.assertNotIn("node-b", p["why"])

    def test_not_confirmed_when_borrower_gpus_are_on_nodes_the_pod_cannot_use(self):
        placement = {"nodes": [node("node-a", {"pool": "a100"}), node("node-b", {"pool": "t4"})],
                     "pods": [pod("pending", "starved", phase="Pending", selector={"pool": "a100"}),
                              pod("run", "borrower", "node-b", gpus=8)]}
        p = self.pair(placement)
        self.assertEqual(p["confirmation"], "unconfirmed")
        self.assertIn("not on nodes", p["why"])

    def test_mixed_affinity_and_shortage_verdict_can_be_confirmed(self):
        placement = {"nodes": [node("node-a", {"pool": "a100"})],
                     "pods": [pod("pending", "starved", phase="Pending", selector={"pool": "a100"}),
                              pod("run", "borrower", "node-a", gpus=8)]}
        self.assertEqual(self.pair(placement, AFFINITY_AND_GPU)["confirmation"], "confirmed")

    def test_affinity_only_verdict_stays_blocked_even_with_placement(self):
        placement = {"nodes": [node("node-a")],
                     "pods": [pod("pending", "starved", phase="Pending"), pod("run", "borrower", "node-a", gpus=8)]}
        r = run(self.items(), [podgroup("p", "starved", AFFINITY)], placement=placement)
        self.assertEqual(r["pairs"], [])
        self.assertEqual(r["starved"][0]["confirmation"], "blocked")

    def test_placement_alone_is_not_enough_without_a_verdict(self):
        placement = {"nodes": [node("node-a")],
                     "pods": [pod("pending", "starved", phase="Pending"), pod("run", "borrower", "node-a", gpus=8)]}
        self.assertEqual(self.pair(placement, podgroups=None)["confirmation"], "unconfirmed")

    def test_different_roots_are_never_confirmed(self):
        items = [queue("borrower", quota=2, alloc=10, req=10), queue("starved", quota=4, alloc=0, req=6)]
        placement = {"nodes": [node("node-a")],
                     "pods": [pod("pending", "starved", phase="Pending"), pod("run", "borrower", "node-a", gpus=8)]}
        p = self.pair(placement, items=items)
        self.assertIsNone(p["shared_ancestor"])
        self.assertEqual(p["confirmation"], "unconfirmed")
        self.assertIn("share no", p["why"])

    def test_no_pending_pod_for_the_starved_queue_stays_unconfirmed(self):
        placement = {"nodes": [node("node-a")], "pods": [pod("run", "borrower", "node-a", gpus=8)]}
        p = self.pair(placement)
        self.assertEqual(p["confirmation"], "unconfirmed")
        self.assertIn("no pending GPU pod", p["why"])

    def test_unsupported_affinity_operator_is_not_guessed(self):
        placement = {"nodes": [node("node-a", {"gen": "5"})],
                     "pods": [pod("pending", "starved", phase="Pending", required=terms(("gen", "Gt", ["3"]))),
                              pod("run", "borrower", "node-a", gpus=8)]}
        p = self.pair(placement)
        self.assertEqual(p["confirmation"], "unconfirmed")
        self.assertIn("cannot evaluate", p["why"])

    def test_required_node_affinity_operators(self):
        nodes = [node("gpu-a", {"pool": "a100"}), node("gpu-t", {"pool": "t4", "spot": "true"})]
        borrower = [pod("run-a", "borrower", "gpu-a", gpus=4), pod("run-t", "borrower", "gpu-t", gpus=4)]
        for expr, expected in ((("pool", "In", ["a100"]), "gpu-a"), (("pool", "NotIn", ["a100"]), "gpu-t"),
                               (("spot", "Exists", []), "gpu-t"), (("spot", "DoesNotExist", []), "gpu-a")):
            placement = {"nodes": nodes, "pods": [pod("pending", "starved", phase="Pending", required=terms(expr))] + borrower}
            p = self.pair(placement)
            self.assertEqual(p["confirmation"], "confirmed", expr)
            self.assertIn(expected, p["why"], expr)
            self.assertEqual(p["why"].count("gpu-"), 1, expr)

    def test_untolerated_taint_makes_a_node_unusable(self):
        taint = {"key": "dedicated", "value": "ml", "effect": "NoSchedule"}
        nodes = [node("node-a", taints=[taint])]
        base = [pod("run", "borrower", "node-a", gpus=8)]
        plain = {"nodes": nodes, "pods": [pod("pending", "starved", phase="Pending")] + base}
        self.assertEqual(self.pair(plain)["confirmation"], "unconfirmed")
        tol = [{"key": "dedicated", "operator": "Equal", "value": "ml", "effect": "NoSchedule"}]
        tolerant = {"nodes": nodes, "pods": [pod("pending", "starved", phase="Pending", tolerations=tol)] + base}
        self.assertEqual(self.pair(tolerant)["confirmation"], "confirmed")

    def test_cordoned_or_too_small_node_is_not_usable(self):
        base = [pod("run", "borrower", "node-a", gpus=2)]
        cordoned = {"nodes": [node("node-a", unschedulable=True)], "pods": [pod("pending", "starved", phase="Pending")] + base}
        self.assertEqual(self.pair(cordoned)["confirmation"], "unconfirmed")
        small = {"nodes": [node("node-a", gpus=2)], "pods": [pod("pending", "starved", phase="Pending", gpus=4)] + base}
        self.assertEqual(self.pair(small)["confirmation"], "unconfirmed")

    def test_only_running_pods_with_gpus_count_as_held(self):
        placement = {"nodes": [node("node-a")],
                     "pods": [pod("pending", "starved", phase="Pending"),
                              pod("not-running", "borrower", "node-a", gpus=4, phase="Pending"),
                              pod("cpu-only", "borrower", "node-a", gpus=0)]}
        self.assertEqual(self.pair(placement)["confirmation"], "unconfirmed")

    def test_queue_comes_from_the_podgroup_when_the_pod_has_no_label(self):
        pgs = [podgroup("p", "starved", CAPACITY),
               {"metadata": {"namespace": "ns", "name": "borrower-pg"}, "spec": {"queue": "borrower"}, "status": {}}]
        placement = {"nodes": [node("node-a")],
                     "pods": [pod("pending", "starved", phase="Pending"),
                              pod("run", "x", "node-a", gpus=4, podgroup_name="borrower-pg", label=False)]}
        self.assertEqual(self.pair(placement, podgroups=pgs)["confirmation"], "confirmed")

    def test_without_placement_nothing_is_confirmed_and_it_is_reported(self):
        r = run(self.items(), [podgroup("p", "starved", CAPACITY)])
        self.assertEqual(r["pairs"][0]["confirmation"], "unconfirmed")
        self.assertFalse(r["placement_checked"])


if __name__ == "__main__":
    unittest.main()
