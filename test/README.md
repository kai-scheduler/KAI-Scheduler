# test (developer notes)

- `e2e/suites/<area>`: Ginkgo e2e suites (allocate, preempt, reclaim, integrations, ...). They need a cluster with KAI installed; locally use `./hack/run-e2e-kind.sh` (`--preserve-cluster`, `--local-images-build`).
- CI label filter: `!autoscale && !scale && !upgrade && !gitops`. Run with `go tool ginkgo` (pinned in `go.mod`), not a globally installed binary:
  ```bash
  go tool ginkgo -r --randomize-all --label-filter '!autoscale && !scale && !upgrade && !gitops' --trace -vv ./test/e2e/suites/<area>
  ```
- Reuse `e2e/modules/` (`resources`, `wait`, `context`, `configurations`, `utils`) for creating workloads and waiting on state; do not add sleeps.
- `e2e/scale/` is the scale-test setup, not part of the normal suite.
- envtest-based controller tests are in `pkg/env-tests` and in `integration_tests` directories next to the code; they run with `go test` and `KUBEBUILDER_ASSETS` (`make envtest`).

## DRA allocation tests

The PR workflow runs the GPU claim and DRA-backed extended resource tests on Kubernetes 1.34.
The `dra-enabled` Kind configuration provides DRA workers and device-plugin workers so the tests can check both paths.
The job fails if any selected test skips. It also checks the generated feature gates and API versions for Kubernetes 1.32 and 1.33 without starting those clusters.

Run these commands from the repository root to create a disposable cluster and run the allocation tests.

```bash
CLUSTER_NAME=kai-dra-test KIND_K8S_TAG=v1.34.0 ./hack/setup-e2e-cluster.sh --feature-config dra-enabled --local-images-build
go tool ginkgo --trace -vv --focus-file='(^|/)dra(_extended_resources)?_test\.go$' ./test/e2e/suites/allocate/resources
```

After testing, remove the cluster with `kind delete cluster --name kai-dra-test`.
