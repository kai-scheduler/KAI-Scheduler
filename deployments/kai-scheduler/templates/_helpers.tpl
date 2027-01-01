{{/*
Returns a non-empty string when installing on OpenShift: either forced via
.Values.openshift or auto-detected from the ClusterVersion CRD. Autodetection
relies on lookup, which returns nil under offline rendering (helm template,
GitOps tools such as ArgoCD) - set openshift=true explicitly there.
*/}}
{{- define "kai-scheduler.openshift" -}}
{{- if or .Values.openshift (lookup "apiextensions.k8s.io/v1" "CustomResourceDefinition" "" "clusterversions.config.openshift.io") -}}
true
{{- end -}}
{{- end -}}

{{/*
Annotations shared by the post-delete cleanup Job and its ServiceAccount and
RBAC resources. PostDelete requires ArgoCD >= 2.10; without the
argocd.argoproj.io annotations ArgoCD treats Helm hook resources as regular
sync-phase resources.
*/}}
{{- define "kai-scheduler.post-delete-hook-annotations" -}}
"helm.sh/hook": post-delete
"helm.sh/hook-delete-policy": hook-succeeded
argocd.argoproj.io/hook: PostDelete
argocd.argoproj.io/hook-delete-policy: BeforeHookCreation,HookSucceeded
{{- end -}}

{{/*
Resolves a component image tag: explicit tag, then global.tag, then the chart
version. When global.fipsMode is "on" or "only", appends "-fips" to whatever tag
resolves so the FIPS image variants are used. Usage:
  {{ include "kai-scheduler.imageTag" (dict "root" $ "tag" .Values.<svc>.image.tag) }}
*/}}
{{- define "kai-scheduler.imageTag" -}}
{{- $tag := .tag | default .root.Values.global.tag | default .root.Chart.AppVersion -}}
{{- if ne .root.Values.global.fipsMode "off" -}}{{- $tag = printf "%s-fips" $tag -}}{{- end -}}
{{- $tag -}}
{{- end -}}

{{/*
Resolves a component image pull policy: explicit pullPolicy, then
global.imagePullPolicy, then IfNotPresent. Usage:
  {{ include "kai-scheduler.imagePullPolicy" (dict "root" $ "pullPolicy" .Values.<svc>.image.pullPolicy) }}
*/}}
{{- define "kai-scheduler.imagePullPolicy" -}}
{{- .pullPolicy | default .root.Values.global.imagePullPolicy | default "IfNotPresent" -}}
{{- end -}}

{{/*
Renders the GODEBUG env entry that forces FIPS 140-3 mode at runtime. Only set
when global.fipsMode is "only" - see docs/fips/README.md for the runtime panic
risk this carries. tlsmlkem=0 works around a crypto/tls gap where its default,
FIPS-allowed X25519MLKEM768 curve preference internally calls the plain X25519
primitive, which unconditionally errors under fips140=only - breaking every
outbound TLS handshake unless the hybrid curve is disabled. See
https://github.com/kubernetes/kubernetes/issues/133743.
Usage: {{- include "kai-scheduler.fipsOnlyEnv" . }}
*/}}
{{- define "kai-scheduler.fipsOnlyEnv" -}}
{{- if eq .Values.global.fipsMode "only" }}
- name: GODEBUG
  value: fips140=only,tlsmlkem=0
{{- end -}}
{{- end -}}

{{/*
Renders the kai-config Config CR. Used by the kai-config-deployer hook
ConfigMap so the operator's input config can be applied via kubectl
out-of-band of the Helm release, and rendered inline as a release resource
when kaiConfig.render=true (GitOps/ArgoCD installs, see docs/gitops/README.md).
See deployments/kai-scheduler/templates/hooks/post/kai-config-deployer/.
*/}}
{{- define "kai-scheduler.kai-config" -}}
apiVersion: kai.scheduler/v1
kind: Config
metadata:
  name: kai-config
  {{- if (.Values.kaiConfig | default dict).render }}
  annotations:
    # SkipDryRunOnMissingResource: ArgoCD dry-runs sync-phase resources before
    # any hook runs; on a fresh cluster the Config CRD is not established yet.
    # ServerSideApply: avoids client-side last-applied size limits on the large
    # CR and adopts a CR previously field-managed by kai-config-deployer.
    argocd.argoproj.io/sync-options: SkipDryRunOnMissingResource=true,ServerSideApply=true
  {{- end }}
spec:
  namespace: {{ .Release.Namespace }}
  global:
    {{- if .Values.global.namespaceLabelSelector }}
    namespaceLabelSelector:
      {{- toYaml .Values.global.namespaceLabelSelector | nindent 6 }}
    {{- end }}
    {{- if .Values.global.podLabelSelector }}
    podLabelSelector:
      {{- toYaml .Values.global.podLabelSelector | nindent 6 }}
    {{- end }}
    {{- if .Values.global.nodePoolLabelKey }}
    nodePoolLabelKey: {{ .Values.global.nodePoolLabelKey | quote }}
    {{- end }}
    {{- if .Values.global.jsonLog }}
    jsonLog: true
    {{- end }}
    {{- if eq .Values.global.fipsMode "only" }}
    fipsOnly: true
    {{- end }}
    {{- if .Values.global.affinity }}
    affinity:
      {{- toYaml .Values.global.affinity | nindent 6 }}
    {{- end }}
    {{- if .Values.global.requireDefaultPodAntiAffinityTerm }}
    requireDefaultPodAntiAffinityTerm: true
    {{- end }}
    {{- if .Values.global.nodeSelector }}
    nodeSelector:
      {{- toYaml .Values.global.nodeSelector | nindent 6 }}
    {{- end }}
    {{- if .Values.global.tolerations }}
    tolerations:
      {{- toYaml .Values.global.tolerations | nindent 6 }}
    {{- end }}
    {{- if .Values.global.daemonsetsTolerations }}
    daemonsetsTolerations:
      {{- toYaml .Values.global.daemonsetsTolerations | nindent 6 }}
    {{- end }}
    {{- if .Values.global.priorityClassName }}
    priorityClassName: {{ .Values.global.priorityClassName | quote }}
    {{- end }}
    {{- if .Values.global.securityContext }}
    securityContext:
      {{- toYaml .Values.global.securityContext | nindent 6 }}
    {{- end }}
    {{- if .Values.global.imagePullSecrets }}
    additionalImagePullSecrets:
      {{- range .Values.global.imagePullSecrets }}
      - {{ .name }}
      {{- end }}
    {{- end }}
    replicaCount: {{ .Values.operator.replicaCount | default 1 }}
    {{- if .Values.global.vpa }}
    vpa:
      {{- toYaml .Values.global.vpa | nindent 6 }}
    {{- end }}
    {{- if .Values.podgrouper.queueLabelKey }}
    queueLabelKey: {{ .Values.podgrouper.queueLabelKey | quote }}
    {{- end }}
    {{- /* GpuSharingMode precedence: nvFractions.set forces NvFractions (validate.yaml has
           already rejected a conflicting explicit mode, so this only guards against a legacy
           gpuSharing value downgrading it); then an explicit (non-empty) mode; then a legacy
           gpuSharing value is passed through (operator derives the mode); when none is set,
           default to NonMemoryEnforced. */}}
    {{- if .Values.global.nvFractions.set }}
    gpuSharingMode: NvFractions
    {{- else if .Values.global.gpuSharingMode }}
    gpuSharingMode: {{ .Values.global.gpuSharingMode }}
    {{- else if not (hasKey .Values.global "gpuSharing") }}
    gpuSharingMode: NonMemoryEnforced
    {{- end }}

  binder:
    service:
      enabled: {{ .Values.binder.enabled }}
      image:
        name: {{ .Values.binder.image.name }}
        repository: {{ .Values.global.registry }}
        tag: {{ include "kai-scheduler.imageTag" (dict "root" $ "tag" .Values.binder.image.tag) }}
        pullPolicy: {{ include "kai-scheduler.imagePullPolicy" (dict "root" $ "pullPolicy" .Values.binder.image.pullPolicy) }}
      {{- if .Values.binder.resources }}
      resources:
        {{- toYaml .Values.binder.resources | nindent 8 }}
      {{- end }}
      {{- if .Values.binder.affinity }}
      affinity:
        {{- toYaml .Values.binder.affinity | nindent 8 }}
      {{- end }}
      {{- if .Values.binder.podDisruptionBudget }}
      podDisruptionBudget:
        {{- if hasKey .Values.binder.podDisruptionBudget "enabled" }}
        enabled: {{ .Values.binder.podDisruptionBudget.enabled }}
        {{- end }}
        {{- if hasKey .Values.binder.podDisruptionBudget "maxUnavailable" }}
        maxUnavailable: {{ .Values.binder.podDisruptionBudget.maxUnavailable }}
        {{- end }}
      {{- end }}
    metricsPort: {{ .Values.binder.ports.metricsPort }}
    resourceReservation:
      {{- if .Values.global.resourceReservation.namespace }}
      namespace: {{ .Values.global.resourceReservation.namespace }}
      {{- end }}
      {{- if .Values.global.resourceReservation.serviceAccount }}
      serviceAccountName: {{ .Values.global.resourceReservation.serviceAccount }}
      {{- end }}
      {{- if .Values.global.resourceReservation.appLabel }}
      appLabel: {{ .Values.global.resourceReservation.appLabel }}
      {{- end }}
      {{- if .Values.binder.runtimeClassName }}
      runtimeClassName: {{ .Values.binder.runtimeClassName }}
      {{- end }}
      image:
        name: {{ .Values.binder.resourceReservationImage.name }}
        repository: {{ .Values.global.registry }}
        tag: {{ include "kai-scheduler.imageTag" (dict "root" $ "tag" .Values.binder.resourceReservationImage.tag) }}
        pullPolicy: {{ include "kai-scheduler.imagePullPolicy" (dict "root" $ "pullPolicy" .Values.binder.resourceReservationImage.pullPolicy) }}
      {{- if .Values.binder.resourceReservationPodResources }}
      podResources:
        {{- toYaml .Values.binder.resourceReservationPodResources | nindent 8 }}
      {{- end }}
    {{- if hasKey .Values.binder "cdiEnabled" }}
    cdiEnabled: {{ .Values.binder.cdiEnabled }}
    {{- end }}
    {{- if .Values.binder.plugins }}
    plugins:
      {{- toYaml .Values.binder.plugins | nindent 6 }}
    {{- end }}

  podGrouper:
    service:
      enabled: {{ .Values.podgrouper.enabled }}
      image:
        name: {{ .Values.podgrouper.image.name }}
        repository: {{ .Values.global.registry }}
        tag: {{ include "kai-scheduler.imageTag" (dict "root" $ "tag" .Values.podgrouper.image.tag) }}
        pullPolicy: {{ include "kai-scheduler.imagePullPolicy" (dict "root" $ "pullPolicy" .Values.podgrouper.image.pullPolicy) }}
      {{- if .Values.podgrouper.resources }}
      resources:
        {{- toYaml .Values.podgrouper.resources | nindent 8 }}
      {{- end }}
      {{- if .Values.podgrouper.affinity }}
      affinity:
        {{- toYaml .Values.podgrouper.affinity | nindent 8 }}
      {{- end }}
      {{- if .Values.podgrouper.podDisruptionBudget }}
      podDisruptionBudget:
        {{- if hasKey .Values.podgrouper.podDisruptionBudget "enabled" }}
        enabled: {{ .Values.podgrouper.podDisruptionBudget.enabled }}
        {{- end }}
        {{- if hasKey .Values.podgrouper.podDisruptionBudget "maxUnavailable" }}
        maxUnavailable: {{ .Values.podgrouper.podDisruptionBudget.maxUnavailable }}
        {{- end }}
      {{- end }}
    {{- $pgArgs := dict }}
    {{- range $k, $v := (.Values.podgrouper.args | default dict) }}
    {{- $_ := set $pgArgs $k $v }}
    {{- end }}
    {{- if hasKey .Values.podgrouper "genericKartaFallback" }}
    {{- $_ := set $pgArgs "genericKartaFallback" .Values.podgrouper.genericKartaFallback }}
    {{- end }}
    {{- if $pgArgs }}
    args:
      {{- toYaml $pgArgs | nindent 6 }}
    {{- end }}

  podGroupController:
    service:
      enabled: {{ .Values.podgroupcontroller.enabled }}
      image:
        name: {{ .Values.podgroupcontroller.image.name }}
        repository: {{ .Values.global.registry }}
        tag: {{ include "kai-scheduler.imageTag" (dict "root" $ "tag" .Values.podgroupcontroller.image.tag) }}
        pullPolicy: {{ include "kai-scheduler.imagePullPolicy" (dict "root" $ "pullPolicy" .Values.podgroupcontroller.image.pullPolicy) }}
      {{- if .Values.podgroupcontroller.resources }}
      resources:
        {{- toYaml .Values.podgroupcontroller.resources | nindent 8 }}
      {{- end }}
      {{- if .Values.podgroupcontroller.affinity }}
      affinity:
        {{- toYaml .Values.podgroupcontroller.affinity | nindent 8 }}
      {{- end }}
      {{- if .Values.podgroupcontroller.podDisruptionBudget }}
      podDisruptionBudget:
        {{- if hasKey .Values.podgroupcontroller.podDisruptionBudget "enabled" }}
        enabled: {{ .Values.podgroupcontroller.podDisruptionBudget.enabled }}
        {{- end }}
        {{- if hasKey .Values.podgroupcontroller.podDisruptionBudget "maxUnavailable" }}
        {{- if lt (int .Values.podgroupcontroller.podDisruptionBudget.maxUnavailable) 1 }}
        {{- fail "podgroupcontroller.podDisruptionBudget.maxUnavailable must be at least 1; 0 would block all voluntary evictions of podgroup-controller" }}
        {{- end }}
        maxUnavailable: {{ .Values.podgroupcontroller.podDisruptionBudget.maxUnavailable }}
        {{- end }}
      {{- end }}

  queueController:
    {{- if .Values.queuecontroller.limitDescendentsOverSubscription }}
    limitDescendentsOverSubscription: {{ .Values.queuecontroller.limitDescendentsOverSubscription }}
    {{- end }}
    service:
      enabled: {{ .Values.queuecontroller.enabled }}
      image:
        name: {{ .Values.queuecontroller.image.name }}
        repository: {{ .Values.global.registry }}
        tag: {{ include "kai-scheduler.imageTag" (dict "root" $ "tag" .Values.queuecontroller.image.tag) }}
        pullPolicy: {{ include "kai-scheduler.imagePullPolicy" (dict "root" $ "pullPolicy" .Values.queuecontroller.image.pullPolicy) }}
      {{- if .Values.queuecontroller.resources }}
      resources:
        {{- toYaml .Values.queuecontroller.resources | nindent 8 }}
      {{- end }}
      {{- if .Values.queuecontroller.affinity }}
      affinity:
        {{- toYaml .Values.queuecontroller.affinity | nindent 8 }}
      {{- end }}
      {{- if .Values.queuecontroller.podDisruptionBudget }}
      podDisruptionBudget:
        {{- if hasKey .Values.queuecontroller.podDisruptionBudget "enabled" }}
        enabled: {{ .Values.queuecontroller.podDisruptionBudget.enabled }}
        {{- end }}
        {{- if hasKey .Values.queuecontroller.podDisruptionBudget "maxUnavailable" }}
        maxUnavailable: {{ .Values.queuecontroller.podDisruptionBudget.maxUnavailable }}
        {{- end }}
      {{- end }}

  admission:
    service:
      enabled: {{ .Values.admission.enabled }}
      image:
        name: {{ .Values.admission.image.name }}
        repository: {{ .Values.global.registry }}
        tag: {{ include "kai-scheduler.imageTag" (dict "root" $ "tag" .Values.admission.image.tag) }}
        pullPolicy: {{ include "kai-scheduler.imagePullPolicy" (dict "root" $ "pullPolicy" .Values.admission.image.pullPolicy) }}
      {{- if .Values.admission.resources }}
      resources:
        {{- toYaml .Values.admission.resources | nindent 8 }}
      {{- end }}
      {{- if .Values.admission.affinity }}
      affinity:
        {{- toYaml .Values.admission.affinity | nindent 8 }}
      {{- end }}
      {{- if .Values.admission.podDisruptionBudget }}
      podDisruptionBudget:
        {{- if hasKey .Values.admission.podDisruptionBudget "enabled" }}
        enabled: {{ .Values.admission.podDisruptionBudget.enabled }}
        {{- end }}
        {{- if hasKey .Values.admission.podDisruptionBudget "maxUnavailable" }}
        maxUnavailable: {{ .Values.admission.podDisruptionBudget.maxUnavailable }}
        {{- end }}
      {{- end }}
    {{- if and (not .Values.global.nvFractions.set) (not .Values.global.gpuSharingMode) (hasKey .Values.global "gpuSharing") }}
    gpuSharing: {{ .Values.global.gpuSharing }}
    {{- end }}
    blockNvidiaVisibleDevices: {{ .Values.global.blockNvidiaVisibleDevices | default false }}
    queueLabelSelector: {{ .Values.admission.queueLabelSelector | default false }}
    webhook:
      port: 443
      targetPort: {{ .Values.admission.ports.webhookPort | default 9443 }}
      probePort: {{ .Values.admission.ports.probePort | default 8081 }}
      metricsPort: {{ .Values.admission.ports.metricsPort | default 8080 }}
    {{- if hasKey .Values.admission "gpuFractionRuntimeClassName" }}
    gpuFractionRuntimeClassName: {{ .Values.admission.gpuFractionRuntimeClassName | quote }}
    {{- else if hasKey .Values.admission "gpuPodRuntimeClassName" }}
    gpuPodRuntimeClassName: {{ .Values.admission.gpuPodRuntimeClassName | quote }}
    {{- end }}

  nodeScaleAdjuster:
    service:
      enabled: {{ .Values.global.clusterAutoscaling }}
      image:
        name: {{ .Values.nodescaleadjuster.image.name }}
        repository: {{ .Values.global.registry }}
        tag: {{ include "kai-scheduler.imageTag" (dict "root" $ "tag" .Values.nodescaleadjuster.image.tag) }}
        pullPolicy: {{ include "kai-scheduler.imagePullPolicy" (dict "root" $ "pullPolicy" .Values.nodescaleadjuster.image.pullPolicy) }}
      {{- if .Values.nodescaleadjuster.resources }}
      resources:
        {{- toYaml .Values.nodescaleadjuster.resources | nindent 8 }}
      {{- end }}
      {{- if .Values.nodescaleadjuster.affinity }}
      affinity:
        {{- toYaml .Values.nodescaleadjuster.affinity | nindent 8 }}
      {{- end }}
    args:
      nodeScaleNamespace: {{ .Values.nodescaleadjuster.scalingPodNamespace }}
      scalingPodImage:
        name: {{ .Values.nodescaleadjuster.scalingPodImage.name }}
        repository: {{ .Values.global.registry }}
        tag: {{ include "kai-scheduler.imageTag" (dict "root" $ "tag" .Values.nodescaleadjuster.scalingPodImage.tag) }}
        pullPolicy: {{ include "kai-scheduler.imagePullPolicy" (dict "root" $ "pullPolicy" .Values.nodescaleadjuster.scalingPodImage.pullPolicy) }}

  scheduler:
    service:
      enabled: {{ .Values.scheduler.enabled }}
      image:
        name: {{ .Values.scheduler.image.name }}
        repository: {{ .Values.global.registry }}
        tag: {{ include "kai-scheduler.imageTag" (dict "root" $ "tag" .Values.scheduler.image.tag) }}
        pullPolicy: {{ include "kai-scheduler.imagePullPolicy" (dict "root" $ "pullPolicy" .Values.scheduler.image.pullPolicy) }}
      {{- if .Values.scheduler.resources }}
      resources:
        {{- toYaml .Values.scheduler.resources | nindent 8 }}
      {{- end }}
      {{- if .Values.scheduler.affinity }}
      affinity:
        {{- toYaml .Values.scheduler.affinity | nindent 8 }}
      {{- end }}
      {{- if .Values.scheduler.podDisruptionBudget }}
      podDisruptionBudget:
        {{- if hasKey .Values.scheduler.podDisruptionBudget "enabled" }}
        enabled: {{ .Values.scheduler.podDisruptionBudget.enabled }}
        {{- end }}
        {{- if hasKey .Values.scheduler.podDisruptionBudget "maxUnavailable" }}
        maxUnavailable: {{ .Values.scheduler.podDisruptionBudget.maxUnavailable }}
        {{- end }}
      {{- end }}
    {{- if and .Values.scheduler.ports .Values.scheduler.ports.metricsPort }}
    schedulerService:
      port: {{ .Values.scheduler.ports.metricsPort }}
      targetPort: {{ .Values.scheduler.ports.metricsPort }}
    {{- end }}

  {{- if or .Values.prometheus.enabled .Values.prometheus.serviceMonitor.enabled }}
  prometheus:
    enabled: {{ .Values.prometheus.enabled }}
    {{- if .Values.prometheus.externalPrometheusUrl }}
    externalPrometheusUrl: {{ .Values.prometheus.externalPrometheusUrl | quote }}
    {{- end }}
    {{- if .Values.prometheus.serviceMonitor.enabled }}
    serviceMonitor:
      enabled: {{ .Values.prometheus.serviceMonitor.enabled }}
    {{- end }}
  {{- end }}

  numaPlacementExporter:
    service:
      {{- if not (kindIs "invalid" .Values.numaPlacementExporter.enabled) }}
      enabled: {{ .Values.numaPlacementExporter.enabled }}
      {{- end }}
      image:
        name: {{ .Values.numaPlacementExporter.image.name }}
        repository: {{ .Values.global.registry }}
        tag: {{ include "kai-scheduler.imageTag" (dict "root" $ "tag" .Values.numaPlacementExporter.image.tag) }}
        pullPolicy: {{ include "kai-scheduler.imagePullPolicy" (dict "root" $ "pullPolicy" .Values.numaPlacementExporter.image.pullPolicy) }}
      {{- if .Values.numaPlacementExporter.resources }}
      resources:
        {{- toYaml .Values.numaPlacementExporter.resources | nindent 8 }}
      {{- end }}
      {{- if .Values.numaPlacementExporter.affinity }}
      affinity:
        {{- toYaml .Values.numaPlacementExporter.affinity | nindent 8 }}
      {{- end }}
    {{- if .Values.numaPlacementExporter.nodeSelector }}
    nodeSelector:
      {{- toYaml .Values.numaPlacementExporter.nodeSelector | nindent 6 }}
    {{- end }}
    {{- if .Values.numaPlacementExporter.tolerations }}
    tolerations:
      {{- toYaml .Values.numaPlacementExporter.tolerations | nindent 6 }}
    {{- end }}
    {{- if .Values.numaPlacementExporter.pollInterval }}
    pollInterval: {{ .Values.numaPlacementExporter.pollInterval | quote }}
    {{- end }}
    {{- if .Values.numaPlacementExporter.driftResyncInterval }}
    driftResyncInterval: {{ .Values.numaPlacementExporter.driftResyncInterval | quote }}
    {{- end }}
    {{- if .Values.numaPlacementExporter.podResourcesHostPath }}
    podResourcesHostPath: {{ .Values.numaPlacementExporter.podResourcesHostPath | quote }}
    {{- end }}
    {{- if .Values.numaPlacementExporter.podResourcesSocket }}
    podResourcesSocket: {{ .Values.numaPlacementExporter.podResourcesSocket | quote }}
    {{- end }}
    {{- if .Values.numaPlacementExporter.sysfsHostPath }}
    sysfsHostPath: {{ .Values.numaPlacementExporter.sysfsHostPath | quote }}
    {{- end }}
{{- end -}}
