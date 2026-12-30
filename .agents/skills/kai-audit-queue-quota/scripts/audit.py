#!/usr/bin/env python3
# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0
"""Audit KAI queues for borrowing, starvation and idle quota (GPU only, read-only).

Implements references/classify.md. Reads `kubectl get queues` (and optionally podgroups) unless
files are given. Fair share and usage are not on the Queue, so they are optional JSON files of the
form {"<queue>": <number>}.

  audit.py                                   # live cluster, via kubectl
  audit.py --queues q.json --podgroups p.json --usage usage.json --fair fair.json --json
"""
import argparse
import json
import re
import subprocess
import sys

UNLIMITED = -1.0
GPU_KEY = "nvidia.com/gpu"
QUEUE_LABEL = "kai.scheduler/queue"
POD_GROUP_ANNOTATION = "pod-group-name"
# Typed PodGroup reasons that mean "the queue's own settings block it", not capacity held by others.
OWN_SETTINGS = {"NonPreemptibleOverQuota", "OverLimit", "QueueDoesNotExist"}
# Fit-error text KAI puts in PodSchedulingErrors (pkg/scheduler/api/common_info/pod_errors.go).
AFFINITY_ERROR = "node affinity/selector"
GPU_SHORT_ERROR = re.compile(r"enough resources: [^\n]*GPU|Insufficient [^\n]*GPU")
IDLE_UTIL = 0.10
IDLE_MIN_QUOTA = 1.0


def quantity(value):
    """Kubernetes quantity (int, float or string such as '300m') -> float."""
    if value is None:
        return None
    if isinstance(value, (int, float)):
        return float(value)
    text = str(value)
    return float(text[:-1]) / 1000 if text.endswith("m") else float(text)


def gpu(resources):
    """Status keys are resource names ('nvidia.com/gpu'); spec keys are 'gpu'."""
    resources = resources or {}
    return quantity(resources.get(GPU_KEY, resources.get("gpu")))


def kubectl_items(*args):
    out = subprocess.run(["kubectl", "get", *args, "-o", "json"], check=True, capture_output=True, text=True)
    return json.loads(out.stdout)["items"]


def read_items(path):
    with open(path) as f:
        return json.load(f)["items"]


def build(items):
    queues = {}
    for item in items:
        spec = item.get("spec") or {}
        status = item.get("status") or {}
        res = (spec.get("resources") or {}).get("gpu") or {}
        queues[item["metadata"]["name"]] = {
            "name": item["metadata"]["name"],
            "parent": spec.get("parentQueue"),
            "quota": quantity(res.get("quota")) if res.get("quota") is not None else 0.0,
            "limit": quantity(res.get("limit")) if res.get("limit") is not None else 0.0,  # unset == 0
            "limit_unset": res.get("limit") is None,
            "alloc": gpu(status.get("allocated")) or 0.0,
            "req": gpu(status.get("requested")) or 0.0,
            "nonpreempt": gpu(status.get("allocatedNonPreemptible")) or 0.0,
            "children": [],
        }
    for q in queues.values():
        if q["parent"] in queues:
            queues[q["parent"]]["children"].append(q["name"])
    return queues


def ancestors(queues, name):
    out = []
    while name in queues and queues[name]["parent"]:
        name = queues[name]["parent"]
        out.append(name)
    return out


def common_ancestor(queues, a, b):
    other = ancestors(queues, b)
    for x in ancestors(queues, a):
        if x in other:
            return x
    return None


def distance(queues, a, b):
    c = common_ancestor(queues, a, b)
    return 999 if c is None else ancestors(queues, a).index(c) + ancestors(queues, b).index(c)


def verdicts(podgroups):
    """queue -> list of (reason, message) from every PodGroup's scheduling conditions."""
    out = {}
    for pg in podgroups:
        queue = (pg.get("spec") or {}).get("queue")
        seen = set()
        for cond in (pg.get("status") or {}).get("schedulingConditions") or []:
            for r in cond.get("reasons") or []:
                seen.add((r.get("reason", ""), str(r.get("message", ""))))
        out.setdefault(queue, []).append(seen)
    return out


class Unsupported(Exception):
    """A placement rule the helper does not evaluate; the pair then stays unconfirmed."""


def pod_gpus(pod):
    total = 0.0
    for c in (pod.get("spec") or {}).get("containers") or []:
        res = c.get("resources") or {}
        total += gpu(res.get("requests")) or gpu(res.get("limits")) or 0.0
    return total


def pod_queue(pod, podgroup_queue):
    meta = pod.get("metadata") or {}
    group = (meta.get("annotations") or {}).get(POD_GROUP_ANNOTATION)
    return podgroup_queue.get((meta.get("namespace", ""), group)) or (meta.get("labels") or {}).get(QUEUE_LABEL)


def expression_matches(labels, e):
    key, op, values = e.get("key"), e.get("operator"), e.get("values") or []
    if op == "In":
        return key in labels and labels[key] in values
    if op == "NotIn":
        return key not in labels or labels[key] not in values
    if op == "Exists":
        return key in labels
    if op == "DoesNotExist":
        return key not in labels
    raise Unsupported(f"node affinity operator {op}")


def affinity_allows(pod_spec, labels):
    """nodeSelector plus required node affinity. Terms are ORed, expressions inside a term ANDed."""
    if any(labels.get(k) != v for k, v in (pod_spec.get("nodeSelector") or {}).items()):
        return False
    required = ((pod_spec.get("affinity") or {}).get("nodeAffinity") or {}).get(
        "requiredDuringSchedulingIgnoredDuringExecution") or {}
    matched = not required.get("nodeSelectorTerms")
    for term in required.get("nodeSelectorTerms") or []:
        if term.get("matchFields"):
            raise Unsupported("node affinity matchFields")
        if all(expression_matches(labels, e) for e in term.get("matchExpressions") or []):
            matched = True
    return matched


def tolerated(taint, tolerations):
    for t in tolerations:
        if t.get("effect") and t["effect"] != taint.get("effect"):
            continue
        exists = t.get("operator", "Equal") == "Exists"
        if not t.get("key"):
            if exists:
                return True
            continue
        if t["key"] == taint.get("key") and (exists or t.get("value", "") == taint.get("value", "")):
            return True
    return False


def usable_nodes(pod, nodes):
    """Names of nodes the pending pod could be placed on if the GPUs there were free."""
    spec, need = pod.get("spec") or {}, pod_gpus(pod)
    out = set()
    for n in nodes:
        nspec = n.get("spec") or {}
        allocatable = gpu((n.get("status") or {}).get("allocatable"))
        if nspec.get("unschedulable") or allocatable is None or allocatable < need:
            continue
        if any(t.get("effect") in ("NoSchedule", "NoExecute") and not tolerated(t, spec.get("tolerations") or [])
               for t in nspec.get("taints") or []):
            continue
        if affinity_allows(spec, (n.get("metadata") or {}).get("labels") or {}):
            out.add(n["metadata"]["name"])
    return out


def pending_pod(pods, queue_name, podgroup_queue):
    """The starved queue's largest pending GPU pod: the one whose placement rules decide the question."""
    pending = [p for p in pods if pod_queue(p, podgroup_queue) == queue_name and not (p.get("spec") or {}).get("nodeName")
               and (p.get("status") or {}).get("phase") == "Pending" and pod_gpus(p) > 0]
    return max(pending, key=lambda p: (pod_gpus(p), p["metadata"]["name"]), default=None)


def held_gpus(pods, queue_name, podgroup_queue, nodes_allowed):
    """node -> GPUs the queue's running pods hold there, restricted to nodes the pending pod may use."""
    held = {}
    for p in pods:
        node_name = (p.get("spec") or {}).get("nodeName")
        if (node_name in nodes_allowed and (p.get("status") or {}).get("phase") == "Running"
                and pod_queue(p, podgroup_queue) == queue_name and pod_gpus(p) > 0):
            held[node_name] = held.get(node_name, 0.0) + pod_gpus(p)
    return held


def placement_for(pods, nodes, starved_queue, podgroup_queue):
    """(pending pod, nodes it may use, why not) for a starved queue; why not is set when unanswerable."""
    pod = pending_pod(pods, starved_queue, podgroup_queue)
    if pod is None:
        return None, set(), f"no pending GPU pod found for {starved_queue} in the pods input"
    try:
        return pod, usable_nodes(pod, nodes), None
    except Unsupported as e:
        return pod, set(), f"cannot evaluate the pending pod's placement rules ({e})"


def placement_verdict(pending, pods, borrower, ancestor, podgroup_queue, state, why):
    """Promote a pair to confirmed only on evidence: the borrower runs GPUs on a node the pod may use."""
    pod, allowed, unanswerable = pending
    if unanswerable:
        return state, f"{unanswerable}; {why}"
    ref = f"{pod['metadata'].get('namespace', '')}/{pod['metadata']['name']}"
    held = held_gpus(pods, borrower, podgroup_queue, allowed)
    if not held:
        return state, f"{borrower}'s GPUs are not on nodes {ref} can use; {why}"
    where = ", ".join(f"{n} ({v:g} GPU)" for n, v in sorted(held.items()))
    if ancestor is None:
        return state, f"{borrower} holds GPUs {ref} could use ({where}), but the queues share no root, so reclaim cannot move them; {why}"
    return "confirmed", f"{borrower} runs GPUs on nodes {ref} can use: {where}"


def confirm(per_podgroup):
    """Return (state, why, shortage). state: blocked | unconfirmed. Never "confirmed" from a verdict alone.

    shortage is True when the verdict shows GPUs are short on the nodes the pod may use; only then can
    pod placement (audit(placement=...)) promote a pair to confirmed.

    A PodGroup verdict can show that the queue is blocked by something other than another queue (own
    settings, node fit, node affinity). It cannot show that a specific borrower holds the GPUs the
    pending pod could use: that needs where the borrower's pods run, which the verdict does not carry.
    So a GPU shortage stays an unconfirmed candidate.

    A PodGroup with several reasons is judged by the first that applies: a typed queue-settings
    reason (OWN_SETTINGS) wins over PodSchedulingErrors, because the queue rule stops the job
    before capacity matters. All reasons seen are listed in `why`.
    """
    if not per_podgroup:
        return "unconfirmed", "no PodGroup verdict available", False
    capacity, mixed, blocked, seen = False, False, [], set()
    for reasons in per_podgroup:
        names = {r for r, _ in reasons}
        seen |= names
        msgs = " ".join(m for _, m in reasons)
        if names & OWN_SETTINGS:
            blocked.append(sorted(names & OWN_SETTINGS)[0])
        elif "PodSchedulingErrors" in names:
            if "single node" in msgs or "requires GPU" in msgs:
                blocked.append("does not fit any node")
            elif AFFINITY_ERROR in msgs and not GPU_SHORT_ERROR.search(msgs):
                # Free GPUs can exist; the pod's nodeSelector/affinity just excludes those nodes.
                blocked.append("node affinity/selector excludes the free nodes")
            elif AFFINITY_ERROR in msgs:
                mixed = True
            else:
                capacity = True
    reasons_seen = ", ".join(sorted(seen)) or "none"
    if capacity:
        return "unconfirmed", ("PodGroup verdict: GPUs are short, not which queue holds them "
                               f"(reasons seen: {reasons_seen})"), True
    if mixed:
        return "unconfirmed", ("PodGroup verdict: node affinity/selector excludes some nodes and GPUs are short on "
                               f"the rest, so a borrower may not hold GPUs this pod can use (reasons seen: {reasons_seen})"), True
    if blocked:
        return "blocked", f"PodGroup verdict: {', '.join(sorted(set(blocked)))} (reasons seen: {reasons_seen})", False
    return "unconfirmed", "no pending verdict reason found", False


def audit(queues, podgroups=None, usage=None, fair=None, usage_in_gpus=False, placement=None):
    """usage is only read as GPUs when the caller says it is: queue_gpu_usage may be in cost units."""
    usage_given = bool(usage)
    usage = (usage or {}) if usage_in_gpus else {}
    fair = fair or {}
    r = {k: [] for k in ("unbounded", "misconfigured", "at_limit", "borrowing", "starved", "idle", "hierarchy", "pairs")}
    orphans = {n for n, q in queues.items() if q["parent"] and q["parent"] not in queues}
    for n in sorted(orphans):
        r["hierarchy"].append(f"orphan: {n} -> missing parent '{queues[n]['parent']}'")
    verdict_by_queue = verdicts(podgroups) if podgroups is not None else {}
    podgroup_queue = {(pg["metadata"].get("namespace", ""), pg["metadata"]["name"]): (pg.get("spec") or {}).get("queue")
                      for pg in podgroups or []}
    pods, nodes = (placement or {}).get("pods", []), (placement or {}).get("nodes", [])
    pending_cache = {}

    for q in (q for q in queues.values() if not q["children"] and q["name"] not in orphans):
        n = q["name"]
        if q["quota"] == UNLIMITED:
            r["unbounded"].append({"queue": n, "allocated": q["alloc"], "requested": q["req"]})
            continue
        if q["limit"] == 0 and q["req"] > 0:
            r["misconfigured"].append({"queue": n, "limit": "unset" if q["limit_unset"] else "0", "requested": q["req"]})
            continue
        if q["limit"] not in (UNLIMITED, 0) and q["alloc"] >= q["limit"] and q["req"] > q["alloc"]:
            r["at_limit"].append({"queue": n, "allocated": q["alloc"], "limit": q["limit"], "requested": q["req"]})
            continue
        if q["alloc"] > q["quota"]:
            r["borrowing"].append({"queue": n, "delta": q["alloc"] - q["quota"], "allocated": q["alloc"],
                                   "non_preemptible": q["nonpreempt"]})
        if q["req"] > q["alloc"] and q["alloc"] < q["quota"]:
            r["starved"].append({"queue": n, "delta": min(q["quota"], q["req"]) - q["alloc"], "tier": "quota"})
        elif n in fair and q["req"] > q["alloc"] and q["alloc"] < fair[n]:
            r["starved"].append({"queue": n, "delta": min(fair[n], q["req"]) - q["alloc"], "tier": "fair-share"})
        if q["quota"] >= IDLE_MIN_QUOTA and q["req"] <= q["alloc"]:
            held = usage.get(n, q["alloc"])
            util = held / q["quota"]
            if util < IDLE_UTIL:
                r["idle"].append({"queue": n, "quota": q["quota"], "allocated": q["alloc"], "utilisation": util,
                                  "basis": "window" if n in usage else "instantaneous", "idle_gpus": q["quota"] - held})

    # Starved queues blocked by their own settings or by node fit are not fairness problems.
    for s in r["starved"]:
        s["confirmation"], s["why"], s["shortage"] = confirm(verdict_by_queue.get(s["queue"])) if podgroups is not None else (
            "unconfirmed", "podgroups not read", False)
    pairable = [s for s in r["starved"] if s["confirmation"] != "blocked"]
    left = {b["queue"]: b["delta"] for b in r["borrowing"]}
    for s in sorted(pairable, key=lambda x: -x["delta"]):
        need = s["delta"]
        # A queue cannot reclaim from itself: it can be borrowing and below fair share at once.
        for b in sorted((b for b in left if left[b] > 0 and b != s["queue"]),
                        key=lambda b: (distance(queues, s["queue"], b), -left[b])):
            if need <= 0:
                break
            d = min(need, left[b])
            anc = common_ancestor(queues, s["queue"], b)
            state, why = s["confirmation"], s["why"]
            if placement is not None and s["shortage"]:
                if s["queue"] not in pending_cache:
                    pending_cache[s["queue"]] = placement_for(pods, nodes, s["queue"], podgroup_queue)
                state, why = placement_verdict(pending_cache[s["queue"]], pods, b, anc, podgroup_queue, state, why)
            r["pairs"].append({"starved": s["queue"], "borrowing": b, "shared_ancestor": anc,
                               "delta": d, "tier": s["tier"], "confirmation": state, "why": why})
            need -= d
            left[b] -= d
        s["unpaired"] = need
    r["borrowing_unpaired"] = {b: v for b, v in left.items() if v > 0}
    r["podgroups_checked"] = podgroups is not None
    r["placement_checked"] = placement is not None
    r["usage_ignored"] = usage_given and not usage_in_gpus

    for q in queues.values():
        if q["children"] and q["quota"] != UNLIMITED:
            total = 0.0
            for c in q["children"]:
                if queues[c]["quota"] == UNLIMITED:
                    total = UNLIMITED
                    break
                total += queues[c]["quota"]
            if total == UNLIMITED or total > q["quota"] + 1e-9:
                r["hierarchy"].append(f"over-committed parent: {q['name']} quota {q['quota']:g} < children "
                                      f"{'unlimited' if total == UNLIMITED else format(total, 'g')}")
    for pg in podgroups or []:
        qn = (pg.get("spec") or {}).get("queue")
        ref = f"{pg['metadata'].get('namespace', '')}/{pg['metadata']['name']}"
        if qn not in queues:
            r["hierarchy"].append(f"unknown queue: podgroup {ref} -> '{qn}' (never scheduled)")
        elif queues[qn]["children"]:
            r["hierarchy"].append(f"non-leaf queue: podgroup {ref} -> '{qn}' (skipped by scheduler, no verdict)")
    return r


def fmt_num(v, unset=False):
    if unset:
        return "unset(=0)"
    return "unlimited" if v == UNLIMITED else f"{v:g}"


def render_table(queues):
    rows = [("queue", "parent", "quota", "limit", "allocated", "requested")]
    for n in sorted(queues, key=lambda n: (len(ancestors(queues, n)), queues[n]["parent"] or "", n)):
        q = queues[n]
        rows.append((n, q["parent"] or "-", fmt_num(q["quota"]), fmt_num(q["limit"], q["limit_unset"]),
                     fmt_num(q["alloc"]), fmt_num(q["req"])))
    widths = [max(len(r[i]) for r in rows) for i in range(6)]
    print("== queues (GPU)")
    for r in rows:
        print("  " + "  ".join(c.ljust(w) for c, w in zip(r, widths)).rstrip())


def render(r):
    p = print
    p("== starved <- borrowing pairs")
    for x in r["pairs"]:
        anc = x["shared_ancestor"] or "none (different roots)"
        p(f"  {x['starved']} <- {x['borrowing']}  via {anc}  {x['delta']:g} GPU  [{x['tier']}, {x['confirmation']}: {x['why']}]")
    if not r["placement_checked"] and any(x["confirmation"] == "unconfirmed" for x in r["pairs"]):
        p("  (pairs stay unconfirmed: pass --pods and --nodes, or --placement, to check where the borrower's pods run)")
    for s in r["starved"]:
        if s["confirmation"] == "blocked":
            p(f"  not a fairness problem: {s['queue']} short {s['delta']:g} ({s['why']})")
        elif s.get("unpaired", 0) > 0:
            p(f"  starved, no borrower left to pair: {s['queue']} short {s['unpaired']:g}")
    for b, v in r["borrowing_unpaired"].items():
        p(f"  borrowing with no starved partner: {b} +{v:g}")
    p("== borrowing queues")
    for x in r["borrowing"]:
        note = ""
        if x["non_preemptible"] > 0:
            note = f"  <- {x['non_preemptible']:g} non-preemptible, cannot be reclaimed"
        p(f"  {x['queue']}: +{x['delta']:g} over quota (allocated {x['allocated']:g}){note}")
    if not r["borrowing"]:
        p("  none")
    p("== idle quota")
    if r["usage_ignored"]:
        p("  historical usage unavailable: units not declared as GPU device counts (--usage-in-gpus); "
          "figures below are instantaneous allocation")
    for x in r["idle"]:
        p(f"  {x['queue']}: quota {x['quota']:g}, allocated {x['allocated']:g}, utilisation {x['utilisation']:.0%} "
          f"({x['basis']}), idle {x['idle_gpus']:g} GPU")
    p("== other")
    for x in r["unbounded"]:
        p(f"  unbounded (quota -1): {x['queue']} allocated {x['allocated']:g}, requested {x['requested']:g}")
    for x in r["misconfigured"]:
        p(f"  misconfigured limit: {x['queue']} limit {x['limit']}, demand {x['requested']:g}")
    for x in r["at_limit"]:
        p(f"  at limit: {x['queue']} {x['allocated']:g}/{x['limit']:g}, wants {x['requested']:g}")
    for h in r["hierarchy"]:
        p(f"  {h}")
    if not r["hierarchy"]:
        scope = "orphans, over-committed parents" + (", jobs on non-leaf or unknown queues" if r["podgroups_checked"]
                                                      else " (PodGroup checks skipped: podgroups not read)")
        p(f"  hierarchy: no problems found (checked: {scope})")


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--queues", help="queues JSON (default: kubectl get queues)")
    ap.add_argument("--podgroups", help="podgroups JSON (default: kubectl get podgroups -A; skipped if unreadable)")
    ap.add_argument("--no-podgroups", action="store_true", help="skip PodGroup checks")
    ap.add_argument("--pods", help="pods JSON (kubectl get pods -A -o json); with --nodes, lets a pair be confirmed")
    ap.add_argument("--nodes", help="nodes JSON (kubectl get nodes -o json); goes with --pods")
    ap.add_argument("--placement", action="store_true", help="read pods and nodes live via kubectl instead of --pods/--nodes")
    ap.add_argument("--usage", help='JSON {"queue": usage over a window}; read as GPUs only with --usage-in-gpus')
    ap.add_argument("--usage-in-gpus", action="store_true",
                    help="declare that --usage is in GPU device counts (queue_gpu_usage can be cost units); "
                         "without it the history is not used and idle figures are instantaneous")
    ap.add_argument("--fair", help='JSON {"queue": fair-share GPUs}')
    ap.add_argument("--json", action="store_true", help="machine-readable output")
    a = ap.parse_args()

    try:
        queues = build(read_items(a.queues) if a.queues else kubectl_items("queues"))
    except (subprocess.CalledProcessError, FileNotFoundError, OSError) as e:
        sys.exit(f"cannot read queues: {e}")
    podgroups = None
    if not a.no_podgroups:
        try:
            podgroups = read_items(a.podgroups) if a.podgroups else kubectl_items("podgroups", "-A")
        except (subprocess.CalledProcessError, FileNotFoundError, OSError):
            print("note: podgroups unreadable, pair confirmation and hierarchy job checks skipped", file=sys.stderr)
    placement = None
    if bool(a.pods) != bool(a.nodes):
        sys.exit("--pods and --nodes go together: a pod's placement means nothing without the nodes' labels and taints")
    try:
        if a.pods:
            placement = {"pods": read_items(a.pods), "nodes": read_items(a.nodes)}
        elif a.placement:
            placement = {"pods": kubectl_items("pods", "-A"), "nodes": kubectl_items("nodes")}
    except (subprocess.CalledProcessError, FileNotFoundError, OSError) as e:
        print(f"note: pods/nodes unreadable ({e}), pairs stay unconfirmed", file=sys.stderr)
    load = lambda path: json.load(open(path)) if path else None
    result = audit(queues, podgroups, load(a.usage), load(a.fair), a.usage_in_gpus, placement)
    result["queues"] = {n: {k: q[k] for k in ("parent", "quota", "limit", "limit_unset", "alloc", "req")} for n, q in queues.items()}
    if a.json:
        print(json.dumps(result, indent=1))
    else:
        render_table(queues)
        render(result)


if __name__ == "__main__":
    main()
