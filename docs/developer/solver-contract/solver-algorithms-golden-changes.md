<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Legacy expected results changed by the disruption objective

The algorithm rewrite intentionally changes the seven fixture outcomes below.
Each change is strictly better under the accepted lexicographic final-effect
objective; none relies on allowing an equal-score placement difference. Existing
fixture names are preserved, although some describe the former victim selection.

Only expected task/job status and placement fields change. Workloads, policy
configuration, retained machinery, mocks and the shared expectation matcher remain
unchanged. The paired comparison runner reconstructs the initial workloads and
does not use these expected-result maps to select or score either solver's result.
Its frozen baseline remains independent of these updated expectations.

| Fixture provider and zero-based case | Former expected victims | New expected victims | First strictly improved score component |
| --- | --- | --- | --- |
| `actions/reclaim/reclaim_elastic_test.go`, 4 | One pod from elastic `running-job0`, plus `running-job1` | Both pods from `running-job0`; `running-job1` remains running | Disrupted jobs: 2 to 1; actual pod evictions remain 2 |
| `actions/reclaim/reclaim_elastic_test.go`, 5 | One pod from each elastic job | Both pods from `running-job1`; `running-job0` remains running | Disrupted jobs: 2 to 1; actual pod evictions remain 2 |
| `actions/preempt/preempt_elastic_test.go`, 3 | One pod from elastic `running_job0`, plus `running_job1` | Both pods from `running_job0`; `running_job1` remains running | Disrupted jobs: 2 to 1; actual pod evictions remain 2 |
| `actions/preempt/preempt_elastic_test.go`, 4 | One pod from each elastic job | Both pods from `running_job1`; `running_job0` remains running | Disrupted jobs: 2 to 1; actual pod evictions remain 2 |
| `actions/integration_tests/reclaim/reclaimFractional_test.go`, 2 | Evict two separate half-GPU jobs, retaining the whole-GPU job | Evict the whole-GPU job, retaining both half-GPU jobs | Disrupted jobs: 2 to 1; actual pod evictions also decrease from 2 to 1 |
| `actions/integration_tests/reclaim/reclaim_test.go`, 19 | Evict the separate one-GPU jobs, retaining the five-GPU job | Evict the five-GPU job, retaining both one-GPU jobs | Disrupted jobs: 2 to 1; actual pod evictions also decrease from 2 to 1 |
| `actions/integration_tests/reclaim/reclaim_test.go`, 20 | Evict the separate two-GPU and one-GPU jobs, retaining the five-GPU job | Evict the five-GPU job, retaining the two smaller jobs | Disrupted jobs: 2 to 1; actual pod evictions also decrease from 2 to 1 |

The objective counts jobs and pods, not the sum of evicted GPU requests. It can
therefore prefer evicting one larger pod over two smaller pods when both choices
pass retained policy and placement validation. Similarly, elastic scheduling does
not require retaining the minimum-sized remainder of every victim job: evicting
the whole job is a legal candidate when accepted by the retained validators.

The integration runner advances released tasks to Pending before checking its
final expectations, while the direct action fixtures observe Releasing or
Pipelined. Expected node checks are preserved for continuing residents and new
placements; newly Pending victims no longer carry a positive expected node.
Fractional GPU-group sharing checks remain enabled, including the two preserved
half-GPU jobs sharing one group and the admitted job using a distinct group.

The old integration names about a single allocation round still exercise their
original multi-round action sequence and pending admissions. Their former choice
of two smaller victims conflicts with the newly accepted job-count objective and
is no longer the expected result. No tie-only difference or unresolved policy
failure was used to justify an expectation change.

## Focused verification

Run with `GOCACHE=/private/tmp/kai-contract-go-cache`:

```sh
go test ./pkg/scheduler/actions/reclaim -run '^(TestHandleReclaim|TestHandleElasticReclaim)$' -count=1
go test ./pkg/scheduler/actions/preempt -run '^TestHandlePreemptElastic$' -count=1
go test ./pkg/scheduler/actions/integration_tests/reclaim -run '^(TestReclaimIntegrationTest|TestReclaimFractionalIntegrationTest)$' -count=1
```

These named legacy tests iterate their original fixture catalogs; their loops do
not expose individual fixture names as Go subtests. No test inputs or test-loop
filtering were changed to narrow execution.

All three commands passed on 2026-12-06 after the expected-result updates
(reported package test times: reclaim 8.676s, preempt 2.004s, integration reclaim
43.561s). `git diff --check` also passed. This focused run does not substitute for
the root task's paired quality comparisons or repository validation.
