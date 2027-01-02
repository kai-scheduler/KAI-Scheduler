include build/makefile/index.mk

CONTROLLER_TOOLS_VERSION ?= v0.20.1
MOCKGEN_VERSION ?= v0.6.0
ADDLICENSE_VERSION ?= v1.2.0
KUSTOMIZE_VERSION ?= v5.0.0
CHANGIE_VERSION ?= v1.25.0

LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p $(LOCALBIN)

CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
MOCKGEN ?= $(LOCALBIN)/mockgen
ADDLICENSE ?= $(LOCALBIN)/addlicense
KUSTOMIZE ?= $(LOCALBIN)/kustomize
CHANGIE ?= $(LOCALBIN)/changie

# Space seperated list of services to build by default
# SERVICE_NAMES := service1 service2 service3
SERVICE_NAMES := podgrouper scheduler binder resourcereservation snapshot-tool scalingpod nodescaleadjuster podgroupcontroller queuecontroller fairshare-simulator admission operator time-based-fairshare-simulator numa-placement-exporter helm-hooks


lint: fmt-go vet-go lint-go
.PHONY: lint

.PHONY: chart-deps
chart-deps:
	@echo "Fetching Helm chart dependencies: kai-scheduler"
	helm dependency build ./deployments/kai-scheduler

.PHONY: check-grafana-dashboards
check-grafana-dashboards: ## Verify the chart's copy of the Grafana dashboards matches docs/metrics/grafana
	@if ! diff -ru docs/metrics/grafana deployments/kai-scheduler/dashboards; then \
		echo "Grafana dashboards are out of sync. Run 'make sync-grafana-dashboards'."; exit 1; fi

.PHONY: sync-grafana-dashboards
sync-grafana-dashboards: ## Copy docs/metrics/grafana into the Helm chart
	cp docs/metrics/grafana/*.json deployments/kai-scheduler/dashboards/

.PHONY: test-chart
test-chart: chart-deps check-grafana-dashboards
	@echo "Running tests for Helm chart: kai-scheduler"
	docker run -t --rm -v ./deployments/kai-scheduler:/apps helmunittest/helm-unittest:3.17.2-0.8.1 . -f 'tests/**/*_test.yaml'

.PHONY: test
test: test-chart envtest-docker-go

.PHONY: build
build: $(SERVICE_NAMES)

# builder is a shared prerequisite so a parallel build (make -j) builds it once.
$(SERVICE_NAMES): builder
	$(MAKE) $(addprefix build-go-,$(GO_BUILD_ARCHS)) SERVICE_NAME=$@
	$(MAKE) docker-build-generic SERVICE_NAME=$@

.PHONY: push
push: $(SERVICE_NAMES)

.PHONY: validate
validate: manifests gen-license generate-mocks lint check-grafana-dashboards
	git diff --exit-code

.PHONY: generate-mocks
generate-mocks: mockgen
	$(MOCKGEN) -source=pkg/binder/binding/interface.go -destination=pkg/binder/binding/mock/binder_mock.go -package=mock_binder
	$(MOCKGEN) -source=pkg/binder/binding/resourcereservation/resource_reservation.go -destination=pkg/binder/binding/resourcereservation/mock/resource_reservation_mock.go -package=mock_resourcereservation
	$(MOCKGEN) -source=pkg/binder/plugins/interface.go -destination=pkg/binder/plugins/mock/plugins_mock.go -package=mock_plugins
	$(MOCKGEN) -source=pkg/binder/plugins/k8s-plugins/common/interface.go -destination=pkg/binder/plugins/k8s-plugins/common/mock/mock_common_plugins.go -package=mock_common_plugins
	$(MOCKGEN) -source=pkg/scheduler/cache/interface.go -destination=pkg/scheduler/cache/cache_mock.go -package=cache
	$(MOCKGEN) -source=pkg/scheduler/api/pod_affinity/cluster_pod_affinity_info.go -destination=pkg/scheduler/api/pod_affinity/mock_cluster_pod_affinity_info.go -package=pod_affinity
	$(MOCKGEN) -source=pkg/scheduler/cache/cluster_info/data_lister/interface.go -destination=pkg/scheduler/cache/cluster_info/data_lister/data_lister_mock.go -package=data_lister
	$(MOCKGEN) -source=pkg/scheduler/k8s_utils/k8s_utils.go -destination=pkg/scheduler/k8s_utils/k8s_utils_mock.go -package=k8s_utils

.PHONY: gen-license
gen-license: addlicense
	$(ADDLICENSE) -c "NVIDIA CORPORATION" -s=only -l apache -v -ignore '.changes/**' -ignore '.changie.yaml' \
		-ignore 'headlamp-plugin/node_modules/**' -ignore 'headlamp-plugin/dist/**' .

.PHONY: headlamp-plugin-build
headlamp-plugin-build: ## Install, lint, type-check, test and build the Headlamp plugin (requires Node.js >= 24)
	npm --prefix headlamp-plugin ci
	npm --prefix headlamp-plugin run lint
	npm --prefix headlamp-plugin run tsc
	npm --prefix headlamp-plugin run test
	npm --prefix headlamp-plugin run build

.PHONY: manifests
manifests: controller-gen kustomize ## Generate ClusterRole and CustomResourceDefinition objects.
	$(CONTROLLER_GEN) rbac:roleName=kai-podgrouper,headerFile="./hack/boilerplate.yaml.txt" paths="./pkg/podgrouper/..." paths="./cmd/podgrouper/..." output:stdout > deployments/kai-scheduler/templates/rbac/podgrouper.yaml
	$(CONTROLLER_GEN) rbac:roleName=kai-binder,headerFile="./hack/boilerplate.yaml.txt" paths="./pkg/binder/..." paths="./cmd/binder/..." output:stdout > deployments/kai-scheduler/templates/rbac/binder.yaml
	$(CONTROLLER_GEN) rbac:roleName=kai-resource-reservation,headerFile="./hack/boilerplate.yaml.txt" paths="./pkg/resourcereservation/..." paths="./cmd/resourcereservation/..." output:stdout > deployments/kai-scheduler/templates/rbac/resourcereservation.yaml
	$(CONTROLLER_GEN) rbac:roleName=kai-scheduler,headerFile="./hack/boilerplate.yaml.txt" paths="./pkg/scheduler/..." paths="./cmd/scheduler/..." output:stdout > deployments/kai-scheduler/templates/rbac/scheduler.yaml
	$(CONTROLLER_GEN) rbac:roleName=kai-node-scale-adjuster,headerFile="./hack/boilerplate.yaml.txt" paths="./pkg/nodescaleadjuster/..." paths="./cmd/nodescaleadjuster/..." output:stdout > deployments/kai-scheduler/templates/rbac/nodescaleadjuster.yaml
	$(CONTROLLER_GEN) rbac:roleName=kai-podgroup-controller,headerFile="./hack/boilerplate.yaml.txt" paths="./pkg/podgroupcontroller/..." paths="./cmd/podgroupcontroller/..." output:stdout > deployments/kai-scheduler/templates/rbac/podgroupcontroller.yaml
	$(CONTROLLER_GEN) rbac:roleName=queuecontroller,headerFile="./hack/boilerplate.yaml.txt" paths="./pkg/queuecontroller/..." paths="./cmd/queuecontroller/..." output:stdout > deployments/kai-scheduler/templates/rbac/queuecontroller.yaml
	$(CONTROLLER_GEN) rbac:roleName=kai-admission,headerFile="./hack/boilerplate.yaml.txt" paths="./pkg/admission/..." paths="./cmd/admission/..." output:stdout > deployments/kai-scheduler/templates/rbac/admission.yaml
	$(CONTROLLER_GEN) rbac:roleName=kai-operator,headerFile="./hack/boilerplate.yaml.txt" paths="./pkg/operator/..." paths="./cmd/operator/..." output:stdout > deployments/kai-scheduler/templates/rbac/operator.yaml
	$(CONTROLLER_GEN) rbac:roleName=kai-numa-placement-exporter,headerFile="./hack/boilerplate.yaml.txt" paths="./pkg/npe/..." paths="./cmd/numa-placement-exporter/..." output:stdout > deployments/kai-scheduler/templates/rbac/numa-placement-exporter.yaml

	$(MAKE) gen-license

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN) ## Download controller-gen locally if necessary.
$(CONTROLLER_GEN): $(LOCALBIN)
	test -s $(LOCALBIN)/controller-gen || GOBIN=$(LOCALBIN) go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_TOOLS_VERSION)

.PHONY: mockgen
mockgen: $(MOCKGEN) ## Download mockgen locally if necessary.
$(MOCKGEN): $(LOCALBIN)
	test -s $(LOCALBIN)/mockgen || GOBIN=$(LOCALBIN) go install go.uber.org/mock/mockgen@$(MOCKGEN_VERSION)

.PHONY: addlicense
addlicense: $(ADDLICENSE) ## Download google-addlicense locally if necessary.
$(ADDLICENSE): $(LOCALBIN)
	test -s $(LOCALBIN)/addlicense || GOBIN=$(LOCALBIN) go install github.com/google/addlicense@$(ADDLICENSE_VERSION)

.PHONY: changie
changie: $(CHANGIE) ## Download changie locally if necessary.
$(CHANGIE): $(LOCALBIN)
	test -s $(LOCALBIN)/changie || GOBIN=$(LOCALBIN) go install github.com/miniscruff/changie@$(CHANGIE_VERSION)

.PHONY: changelog
changelog: changie ## Add a changelog entry. Agents: make changelog KIND=Fixed BODY="..." AUTHOR="<github-user>" ISSUE="<pr-or-issue-number>". Humans: make changelog (interactive).
	@if [ -n "$(KIND)" ] && [ -n "$(BODY)" ]; then \
		kind_lower=$$(echo "$(KIND)" | tr '[:upper:]' '[:lower:]'); \
		ts=$$(date '+%Y%m%d-%H%M%S'); \
		out=".changes/unreleased/$${kind_lower}-$${ts}.yaml"; \
		printf 'kind: %s\nbody: |-\n  %s\n' "$(KIND)" "$(BODY)" > "$${out}"; \
		if [ -n "$(AUTHOR)" ] || [ -n "$(ISSUE)" ]; then \
			printf 'custom:\n  Author: "%s"\n  Issue: "%s"\n' "$(AUTHOR)" "$(ISSUE)" >> "$${out}"; \
		fi; \
		echo "Created $${out}"; \
	elif [ -n "$(KIND)" ] || [ -n "$(BODY)" ]; then \
		echo "Both KIND and BODY must be set for non-interactive mode"; exit 1; \
	else \
		$(CHANGIE) new; \
	fi

.PHONY: changelog-release
changelog-release: changie ## Fold unreleased fragments into CHANGELOG.md as VERSION and clear them. Usage: make changelog-release VERSION=v0.17.0
	@test -n "$(VERSION)" || { echo "VERSION is required, e.g. make changelog-release VERSION=v0.17.0"; exit 1; }
	CHANGIE=$(CHANGIE) bash hack/changelog-fold.sh $(VERSION)

.PHONY: changelog-preview
changelog-preview: changie ## Preview the next release section without writing anything. Usage: make changelog-preview VERSION=v0.17.0
	@test -n "$(VERSION)" || { echo "VERSION is required, e.g. make changelog-preview VERSION=v0.17.0"; exit 1; }
	$(CHANGIE) batch $(VERSION) --dry-run

.PHONY: images-manifest
images-manifest: ## Generate images.yaml for a release. Usage: make images-manifest VERSION=v0.17.0 DOCKER_REPO_BASE=ghcr.io/kai-scheduler/kai-scheduler
	@test -n "$(VERSION)" || { echo "VERSION is required, e.g. make images-manifest VERSION=v0.17.0"; exit 1; }
	bash hack/generate-images-manifest.sh "$(VERSION)" "$(DOCKER_REPO_BASE)" "$(SERVICE_NAMES)" > images.yaml

.PHONY: subcharts-manifest
subcharts-manifest: ## Generate subcharts.yaml, the sub-chart versions in the chart just built.
	bash hack/subchart-versions.sh locked > subcharts.yaml



KUSTOMIZE_INSTALL_SCRIPT ?= "https://raw.githubusercontent.com/kubernetes-sigs/kustomize/master/hack/install_kustomize.sh"
.PHONY: kustomize
kustomize: $(KUSTOMIZE)
$(KUSTOMIZE): $(LOCALBIN)
	test -s $(LOCALBIN)/kustomize || { curl -Ss $(KUSTOMIZE_INSTALL_SCRIPT) --output install_kustomize.sh && bash install_kustomize.sh $(subst v,,$(KUSTOMIZE_VERSION)) $(LOCALBIN); rm install_kustomize.sh; }

# Benchmark targets
BENCHSTAT ?= go tool benchstat
BENCH_OUTPUT ?= benchmark-results.txt
# pkg/scheduler/actions/reclaim is excluded from the default benchmark sweep
# because some reclaim benchmarks require -benchtime=1x and only a curated subset
# should run in CI.
BENCH_SPECIAL_PACKAGES := ./pkg/scheduler/actions/reclaim
BENCH_SPECIAL_REGEX := '^BenchmarkReclaim(WithMissingPVCJobs|UnschedulableDistributedJob_((10|50|100)Node|AntiAffinity100Node))$$'

.PHONY: benchmark
benchmark: private SHELL := /bin/bash
benchmark: envtest ## Run benchmarks and output results (use BENCH_OUTPUT=file.txt to customize output)
	@echo "Running benchmarks..."
	@set -eo pipefail; \
	action_pkgs="$$(go list ./pkg/scheduler/actions/... | grep -vE '/pkg/scheduler/actions/reclaim$$')"; \
	KUBEBUILDER_ASSETS="$(shell $(ENVTEST) use $(ENVTEST_K8S_VERSION) -p path --bin-dir $(LOCALBIN))" \
	go test -bench=. -benchmem -count=6 -run=^$$ $$action_pkgs | tee $(BENCH_OUTPUT); \
	KUBEBUILDER_ASSETS="$(shell $(ENVTEST) use $(ENVTEST_K8S_VERSION) -p path --bin-dir $(LOCALBIN))" \
	go test -bench=$(BENCH_SPECIAL_REGEX) -benchmem -benchtime=1x -count=6 -run=^$$ $(BENCH_SPECIAL_PACKAGES) | tee -a $(BENCH_OUTPUT); \
	go test -bench=. -benchmem -count=6 -run=^$$ ./pkg/scheduler/api/node_info | tee -a $(BENCH_OUTPUT); \
	go test -bench='^BenchmarkSubSetNodesFn$$' -benchmem -count=6 -run=^$$ ./pkg/scheduler/plugins/topology | tee -a $(BENCH_OUTPUT)

.PHONY: benchmark-docker
benchmark-docker: builder gocache ## Run benchmarks in Docker
	@echo "Running benchmarks in Docker..."
	${DOCKER_GO_COMMAND} make benchmark

.PHONY: benchmark-compare
benchmark-compare: ## Compare benchmark results (requires baseline.txt and benchmark-results.txt)
	@echo "Comparing benchmarks..."
	$(BENCHSTAT) baseline.txt benchmark-results.txt
