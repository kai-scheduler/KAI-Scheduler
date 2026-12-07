# Copyright 2025 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0

# kubectl is rebuilt here: upstream releases ship x/net older than the fix for GO-2026-6860.
# Drop once an upstream release carries x/net >= v0.62.0.
FROM --platform=$BUILDPLATFORM golang:1.26.10 AS kubectl
ARG KUBECTL_VERSION=v1.37.2
ARG TARGETARCH
RUN git clone --depth 1 --branch ${KUBECTL_VERSION} https://github.com/kubernetes/kubernetes /src
WORKDIR /src
RUN go get golang.org/x/net@v0.63.0 && go work vendor
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags "-s -w -X k8s.io/component-base/version.gitVersion=${KUBECTL_VERSION} -X k8s.io/client-go/pkg/version.gitVersion=${KUBECTL_VERSION}" \
    -o /kubectl ./cmd/kubectl \
    && go version -m /kubectl | grep -E 'golang.org/x/net[[:space:]]+v0.63.0([[:space:]]|$)'

FROM alpine:3.24
RUN apk add --no-cache --upgrade bash ca-certificates 'zlib>=1.4-r0'
COPY --from=kubectl /kubectl /usr/bin/kubectl

COPY deployments/kai-scheduler/crds /internal-crds
COPY NOTICE /NOTICE
COPY deployments/crd-upgrader/apply-crds.sh /apply-crds.sh
RUN chmod 0755 /apply-crds.sh

USER 65532:65532
CMD ["/apply-crds.sh"]
