# Usage Database Authentication

*Status: Proposed*

Related: [#2639](https://github.com/kai-scheduler/KAI-Scheduler/issues/2639) (request), [kai-scheduler/api#34](https://github.com/kai-scheduler/api/pull/34) and [#2640](https://github.com/kai-scheduler/KAI-Scheduler/pull/2640) (prototype of an earlier revision of this design, draft)

> Goals and background of time-based fair share are in [`time-based-fairshare.md`](time-based-fairshare.md), and the way the scheduler fetches usage is in [`data-fetching.md`](data-fetching.md). This document covers one thing: how the usage database client authenticates.

## Motivation

Time-based fair share reads queue usage from a Prometheus-compatible store. The store can be external, and a shared metrics store is usually not open: it sits behind basic auth or a token. Examples are VictoriaMetrics behind vmauth, Mimir, Thanos behind a gateway, and managed Prometheus services.

The use case that drives this: several clusters each run KAI and order their queues by the usage of the same teams across all clusters. The usage is aggregated in one central store, so every scheduler queries that store instead of an in-cluster Prometheus. Such a store is often served with a certificate from a private CA.

Today there is no way to give the client a credential or a CA:

- The Prometheus client is built from the address alone ([`prometheus.go`](../../../../pkg/scheduler/cache/usagedb/prometheus/prometheus.go), `NewPrometheusClient`). It trusts only the system roots in the scheduler image.
- `connectionString` is a field of the SchedulingShard, and the operator copies it into the scheduler ConfigMap. A credential in the URL is plain text in both objects, and in Git for a GitOps install. The scheduler also prints the connection string at log level 3 ([`hub.go`](../../../../pkg/scheduler/cache/usagedb/hub.go), `GetClient`).
- `connectionStringEnvVar` names an environment variable, but nothing can set it. The operator builds the environment of the scheduler container itself ([`resources_for_shard.go`](../../../../pkg/operator/operands/scheduler/resources_for_shard.go), `deploymentForShard`), and neither Config nor SchedulingShard has a field for extra environment variables or Secret references.

The workaround is an authenticating reverse proxy next to the scheduler, restricted by a NetworkPolicy, with `connectionString` pointing at it. That is one more component to run for a single HTTP header.

## Goals

- The usage database client can send basic auth or an `Authorization` header, and can trust a private CA.
- A credential lives only in a Secret. It is not in the SchedulingShard, the scheduler ConfigMap, the pod spec or the logs, and it is only sent over TLS to the host the user named.
- A rotated Secret or CA is picked up without a scheduler restart.
- Every configuration error that the operator can detect fails the reconcile and leaves the running scheduler as it is.
- With `auth` unset, nothing changes: the operator renders a byte-identical Deployment and ConfigMap.

## Non-Goals

- Client certificates, `insecureSkipVerify` and other TLS settings beyond a CA. They fit under the same `tls` block later.
- OAuth2, SigV4 and other schemes that need a token exchange or request signing.
- Authentication for any usage database client other than `prometheus`.
- Authentication for the operator's own probe of `spec.prometheus.externalPrometheusUrl` (see [Interaction with `externalPrometheusUrl`](#interaction-with-externalprometheusurl)).
- A general way to add environment variables or volumes to the scheduler pod.

## API

The SchedulingShard and the scheduler configuration get different types. The SchedulingShard only accepts references to Secrets and ConfigMaps. File paths exist only in the scheduler configuration, which the operator writes.

### SchedulingShard

A new optional `auth` block on `usageDBConfig`:

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
spec:
  usageDBConfig:
    clientType: prometheus
    connectionString: https://metrics.example.com/prometheus
    auth:
      basicAuth:
        username:
          name: kai-usage-db
          key: username
        password:
          name: kai-usage-db
          key: password
      # or, instead of basicAuth:
      authorization:
        type: Bearer          # default
        credentials:
          name: kai-usage-db
          key: token
      tls:
        ca:
          configMap:
            name: metrics-ca
            key: ca.crt
```

The types go in `github.com/kai-scheduler/api/usagedb`, next to `UsageDBConfig`, and reuse the Prometheus Operator types. The api module already imports `monitoringv1`.

```go
type UsageDBConfig struct {
    // ...
    // Auth configures how the client authenticates to the usage database.
    // If not set, requests carry no credentials.
    Auth *Auth `json:"auth,omitempty"`
}

// BasicAuth and Authorization are mutually exclusive.
type Auth struct {
    BasicAuth     *monitoringv1.BasicAuth         `json:"basicAuth,omitempty"`
    Authorization *monitoringv1.SafeAuthorization `json:"authorization,omitempty"`
    TLS           *TLS                            `json:"tls,omitempty"`
}

type TLS struct {
    // CA used to verify the server certificate. When set, it replaces
    // the system roots.
    CA *monitoringv1.SecretOrConfigMap `json:"ca,omitempty"`
}
```

A user cannot name a file in the SchedulingShard, so the shard cannot make the scheduler read and send its own service account token or any other file in its pod.

### Scheduler configuration

The scheduler-only type lives in this repository, in `pkg/scheduler/cache/usagedb/api`, and is a new top-level field of the scheduler configuration:

```go
type SchedulerConfiguration struct {
    // ...
    UsageDBConfig *usagedbapi.UsageDBConfig `yaml:"usageDBConfig,omitempty" json:"usageDBConfig,omitempty"`
    // Written by the operator from usageDBConfig.auth of the SchedulingShard.
    UsageDBAuth *usagedbapi.FileAuth `yaml:"usageDBAuth,omitempty" json:"usageDBAuth,omitempty"`
}

type FileAuth struct {
    BasicAuth     *FileBasicAuth     `yaml:"basicAuth,omitempty" json:"basicAuth,omitempty"`
    Authorization *FileAuthorization `yaml:"authorization,omitempty" json:"authorization,omitempty"`
    CAFile        string             `yaml:"caFile,omitempty" json:"caFile,omitempty"`
}

type FileBasicAuth struct {
    UsernameFile string `yaml:"usernameFile" json:"usernameFile"`
    PasswordFile string `yaml:"passwordFile,omitempty" json:"passwordFile,omitempty"`
}

type FileAuthorization struct {
    Type            string `yaml:"type" json:"type"`
    CredentialsFile string `yaml:"credentialsFile" json:"credentialsFile"`
}
```

`usageDBConfig.auth` is never set in the scheduler configuration. If it is, for example in a configuration written by hand, the scheduler fails with a message that says to use `usageDBAuth` or let the operator mount the Secrets.

### DeepCopy

`UsageDBConfig.DeepCopy()` in the api module (v0.2.0 through v0.3.0) is written by hand and copies the fields one by one. The generated `SchedulingShardSpec.DeepCopyInto` calls it, and so does `getUsageDBConfig` in the operator. A new `Auth` field that it does not copy is dropped on every cached `Get`, and the operator would render a scheduler without authentication and without any error.

The api change therefore also:

- generates `DeepCopy` for `Auth` and `TLS` (`+kubebuilder:object:generate=true`), so the nested `*SecretKeySelector` and `SecretOrConfigMap` pointers are copied,
- makes `UsageDBConfig.DeepCopy()` call `Auth.DeepCopy()`,
- adds a test that fills every field of `UsageDBConfig` through reflection and checks that `DeepCopy` returns an equal value that shares no pointers. A field added later without a copy fails that test.

### Validation

`UsageDBConfig.Validate()` in the api module checks the shard. The operator calls it before it renders anything.

- `basicAuth` and `authorization` are mutually exclusive. `auth` with only `tls` is valid.
- `basicAuth` needs a username. The password is optional.
- `authorization` needs credentials. Its type defaults to `Bearer`. `Basic` is rejected in any letter case.
- Every reference needs a `name` and a `key`. `optional: true` is rejected: a credential or CA that may be missing has no meaning here.
- `tls.ca` sets exactly one of `secret` and `configMap`.
- `auth` requires `clientType: prometheus`.
- `auth` requires a literal `connectionString`. `connectionStringEnvVar` is rejected together with `auth`, and so is an empty connection string, which the operator would otherwise fill with a URL the user did not name.
- With `auth`, the connection string must parse with `url.Parse` as an absolute `https` URL with a host and without userinfo. Plain `http` would send the credential in clear text. Userinfo would replace the `auth` header, because Go's HTTP client turns it into an `Authorization` header before the transport runs, and the `prometheus/common` round trippers leave an existing header alone.

The URL check is an exported function of the api module, so the scheduler runs the same check on its own configuration.

## Semantics

### Operator

For a SchedulingShard with `auth`, the operator does four things. A shard without `auth` takes none of these paths.

**Checks the referenced objects.** Before it renders the Deployment, the operator gets every referenced Secret and ConfigMap from the namespace KAI runs in and checks the key. A Secret used for `basicAuth` or `authorization` must also carry the label `kai.scheduler/usage-db-auth: "true"`. The label limits what a shard can point at: without it, anyone who can edit a SchedulingShard could send any Secret in the KAI namespace, such as a webhook key, to the store. Secrets and ConfigMaps used only for the CA need no label, because the CA is never sent.

If a check fails, the reconcile of the shard fails with an error that names the field, the object and the key, and the running scheduler is left as it is. The reason is that the scheduler Deployment uses the `Recreate` strategy: a new pod that cannot mount its volume stays in `ContainerCreating` after the old pod is gone, so a mistyped Secret name would leave the shard with no scheduler. The operator's ClusterRole already has `get`, `list` and `watch` on Secrets and ConfigMaps.

**Watches the referenced objects.** The shard controller today watches SchedulingShard, Config, Lease and Pod. It gains a watch on Secrets and ConfigMaps in the KAI namespace, mapped to the shards that reference them by name. Creating a missing Secret, or adding the label, then reconciles the shard at once, instead of after the controller's exponential backoff, which can reach about 17 minutes. A change to the content of an object does not change the desired state, so it restarts nothing.

**Mounts the keys.** It adds one projected volume, `usage-db-auth`, to the scheduler pod, mounted read-only at `/etc/usage-db-auth`. The volume has one source per referenced value, in a fixed order: `basicAuth.username`, `basicAuth.password`, `authorization.credentials`, `tls.ca`. Each source maps its key to a fixed file name: `username`, `password`, `credentials`, `ca.crt`. Two values from the same Secret are two sources, not one source with two items. The volume is therefore built without iterating over a map, and the operator's `reflect.DeepEqual` comparison sees the same pod template on every reconcile. No `subPath` is used, because the kubelet does not update files mounted with `subPath`.

**Writes the scheduler configuration.** In the ConfigMap, `usageDBConfig` has no `auth`, and `usageDBAuth` holds the paths of the mounted files:

```yaml
usageDBConfig:
  clientType: prometheus
  connectionString: https://metrics.example.com/prometheus
usageDBAuth:
  basicAuth:
    usernameFile: /etc/usage-db-auth/username
    passwordFile: /etc/usage-db-auth/password
  caFile: /etc/usage-db-auth/ca.crt
```

The operator writes the default `Bearer` into `authorization.type`, so the scheduler never sees an empty type. The ConfigMap holds no credential and no Secret name. The scheduler needs no RBAC on Secrets, because the kubelet delivers the files.

Changing `auth` on the shard changes the Deployment and the ConfigMap, and the scheduler restarts, as it does for other shard changes. Changing only the content of a Secret or ConfigMap restarts nothing.

### Scheduler

`GetClientFn` gains an `auth *FileAuth` argument. The fake clients ignore it, and the hub rejects a non-nil `auth` for any client type other than `prometheus`.

Before it builds the client, the scheduler runs the same URL check as the operator. With the operator in front, that check cannot fail. It exists for configurations written by hand.

The Prometheus client builds its transport from `github.com/prometheus/common/config` v0.67.5, which is already a dependency:

- **Base.** The innermost transport is a clone of `promapi.DefaultRoundTripper`, so the client keeps its default dialer, timeouts and proxy settings.
- **CA.** With `caFile`, the base is wrapped by `NewTLSRoundTripper` with `TLSRoundTripperSettings{CA: NewFileSecret(caFile)}`. The round tripper hashes the CA file on every request and builds a new transport when it changes. When `caFile` is set, the system roots are not used.
- **Basic auth.** `NewBasicAuthRoundTripper(NewFileSecret(usernameFile), password, rt)`. Without `passwordFile`, `password` must be an untyped `nil`. `NewFileSecret("")` would fail every request with `open : no such file`, and a nil `*FileSecret` stored in the interface panics on `Fetch`.
- **Authorization.** `NewAuthorizationCredentialsRoundTripper(type, NewFileSecret(credentialsFile), rt)`. The function does not default an empty type and would send `" <token>"`, so the scheduler sets `Bearer` when the type is empty, and rejects `Basic` in any letter case.
- **Redirects.** `promapi.NewClient` follows redirects, and the round tripper adds the credential again on every hop: `http.Client` strips `Authorization` on a cross-host redirect only when the header was set on the request, not when a transport adds it. The scheduler therefore passes `promapi.Config.Client` with a `CheckRedirect` that refuses any redirect whose scheme, host or port differs from the configured URL. A refused redirect is a fetch failure.

Behavior:

- **Rotation.** The credential files are read on every request, and the CA file is hashed on every request. After a Secret or ConfigMap changes, the kubelet updates the mounted file within its sync period, and the next usage fetch uses the new value. Surrounding whitespace in a credential file, such as a trailing newline, is trimmed.
- **The scheduler reads files only.** It does not call the API server for credentials.
- **Creation failures.** As today, an error from `GetClient` stops the scheduler (`error getting usage db client`). Every condition that can cause one is also checked by the operator, so with the operator it means a bug, not a configuration mistake. The files are mounted before the container starts, so they exist at creation time.
- **Fetch failures.** A file that cannot be read, a TLS error, a refused redirect, a 401 or a 403 fail that fetch, not the scheduler. The existing handling applies: the scheduler keeps the last usage until `stalenessPeriod` and then treats usage as unavailable.
- **Fetch failures are counted.** Today a failed fetch is only a `V(1)` log line, so a rejected credential after a rotation silently turns off usage-based ordering once `stalenessPeriod` passes. A new counter, `usage_db_fetch_failures_total`, in the scheduler's metrics namespace, has a `reason` label: `unauthorized` (401 or 403), `credentials` (a file that cannot be read), `tls`, `redirect` and `other`. It counts failures with and without `auth`.

### Logging

The scheduler stops logging the raw connection string, with or without `auth`, and also for a connection string from `connectionStringEnvVar`.

- A connection string is logged in a reduced form only when `url.Parse` returns a URL with scheme `http` or `https`, a host and no opaque part. The logged form is `scheme://host[:port]/path`. Userinfo is dropped entirely, not only its password, because `https://TOKEN@host` carries the secret in the user name. The query and fragment are dropped, because they may hold a token.
- Anything else is logged as `<redacted>`. That includes `user:pass@host:9090`, which `url.Parse` accepts as an opaque URL with scheme `user`.
- Errors do not carry the raw string. `url.Parse` errors embed it (`parse "https://user:pass@host:badport": invalid port`), and `NewPrometheusClient` wraps them into the error that `NewScheduler` returns. They are replaced by `invalid usage db connection string` and the reduced form.

### Interaction with `externalPrometheusUrl`

`spec.prometheus.externalPrometheusUrl` of the Config does several things today:

- `getUsageDBConfig` uses it as the connection string of a shard that sets none, when `spec.prometheus.enabled` is false.
- With `spec.prometheus.enabled: true`, it makes the operator skip the in-cluster Prometheus CR and the `usage-prometheus` Service, and create ServiceMonitors for the external instance when `serviceMonitor.enabled` is true.
- It starts a health probe in the operator, which requests `<url>/api/v1/status/config` without credentials and sets the Config's `Available` condition to false on any non-2xx answer.

This design does not change any of that. A shard with `auth` must set its own `connectionString`, so `externalPrometheusUrl` is never used as the address of an authenticated store. Two combinations are supported:

| Setup | Config `spec.prometheus` | Shard `usageDBConfig` |
|---|---|---|
| Each cluster runs its own Prometheus or agent, which scrapes KAI through the ServiceMonitors and remote-writes to the central store. | `enabled: true`, `externalPrometheusUrl` set to the cluster's own Prometheus, which does not require authentication, `serviceMonitor.enabled: true` | `connectionString` of the central store, and `auth` |
| The user scrapes KAI with their own configuration, and KAI manages no Prometheus objects. | `enabled: false`, no `externalPrometheusUrl` | `connectionString` of the central store, and `auth` |

Setting `externalPrometheusUrl` to the authenticated store itself is not supported: the probe fails and the Config reports `Available=False`. Giving the probe credentials is possible later, but the Config is cluster-wide and `auth` is per shard, so it needs its own decision.

### Status reporting

A failed reconcile is not visible on the SchedulingShard today. `lastDesiredState` is set only when `DesiredState` succeeds. The deferred `ReconcileStatus` then writes `Reconciling=False` with `Reconciliation completed successfully`. `IsDeployed` and `IsAvailable` run over an empty list and return true, and `HasMissingDependencies` returns `""` for anything that is not a `*kaiv1.Config`. Every `Validate()` failure and every missing Secret therefore appears only in the operator log, while the shard shows Ready with its old configuration.

Fixing this changes the shared status code of all operands, so it is a separate pull request, not part of this feature:

- an operand keeps the error of its last `DesiredState` call,
- `ReconcileStatus` writes `Reconciling=False` with reason `ReconcileFailed` and that error instead of the success message,
- `IsDeployed` and `IsAvailable` do not report true when the desired state could not be computed.

The errors of this feature name fields, objects and keys, never values, so they can go into a condition message.

### Compatibility

- `auth` is optional. A shard without it gets a byte-identical Deployment and ConfigMap, so upgrading the operator does not restart schedulers because of this feature.
- `connectionString` and `connectionStringEnvVar` keep their meaning when `auth` is not set.
- `GetClientFn` changes its signature. A client registered through `NewClientResolver` from outside this repository must add the argument.
- The log lines for the connection string and the error of an invalid connection string change as described above.
- The fixed `DeepCopy` is in a new api release. The operator must use that release or later before it reads `auth`.

## Alternatives Considered

| Alternative | Why not |
|---|---|
| Credential in the connection string (`https://user:pass@host`) | Plain text in the SchedulingShard, the ConfigMap and Git. |
| One `Auth` type for the SchedulingShard and the scheduler configuration, with both Secret references and `*File` paths | The `*File` fields would be in the CRD. Anyone who can edit a shard could point `credentialsFile` at the scheduler's service account token and `connectionString` at their own host. One `Validate()` would also have to serve two callers with opposite rules. |
| `connectionStringEnvVar`, plus a new `env` / `envFrom` field on the shard | An environment variable is fixed at pod start, so rotation needs a restart. The whole URL becomes the secret. Arbitrary environment variables for the scheduler are a much wider API than one header. |
| The scheduler reads the Secret through the API server | The scheduler would need RBAC on Secrets and a watch for rotation. Mounting keeps Secret access with the kubelet. |
| The operator copies the values into the ConfigMap or a Secret it generates | A second copy of the credential to keep in sync and to protect. |
| An authenticating proxy in front of the store | Works today, and is the workaround. It is an extra Deployment, Service and NetworkPolicy per cluster. |
| `auth` on the Config (`spec.prometheus`) instead of the shard | The connection string is per shard, and shards can point at different stores. The credential belongs next to the address it is for. |
| Allow `http://` with `auth`, with a warning | A warning in the operator log does not stop the credential from going out in clear text. |
| Follow redirects to any host, as `promapi` does today | The credential is sent to whatever host the redirect names. |

## Open Questions

| # | Question | Proposal |
|---|---|---|
| 1 | Validate only in Go, or also with CEL rules in the CRD so the API server rejects an invalid shard? | Start with Go. Add CEL for the mutual exclusions and the `https` rule if reviewers want admission-time errors. |
| 2 | Is the `kai.scheduler/usage-db-auth` label on credential Secrets worth the extra step for users? SchedulingShard is cluster-scoped, so whoever edits it usually has wide access already. | Keep it. It costs one label and keeps a shard from naming any Secret in the KAI namespace. |
| 3 | Watch Secrets and ConfigMaps in the KAI namespace, or return a short `RequeueAfter` on a missing object? | The watch. It reacts at once and is limited to one namespace. If the cache cost is a concern, `RequeueAfter: 30s` on this error only is the fallback. |
| 4 | Should the status change land before this feature? | Not required. The feature is usable with the operator log, and the status change helps every operand. |

## Test Plan

Unit tests in the api repository:

- `Validate()`: each rule above, including `Basic` in mixed case, `optional: true`, `auth` with a non-`prometheus` client, `auth` with `connectionStringEnvVar` or no connection string, and `http`, userinfo and opaque URLs.
- `DeepCopy`: a fully filled `UsageDBConfig` with `auth` survives `DeepCopy` and `SchedulingShardSpec.DeepCopyInto` and shares no pointers with the original.

Unit tests for the operator:

- A shard read through the cached client keeps `auth` (`DeepCopy` through a cached `Get`).
- The projected volume and the `usageDBAuth` paths, for each combination of values. Rendering the same shard twice gives equal objects.
- A shard without `auth` renders a Deployment and a ConfigMap that are byte-identical to the current output.
- A missing Secret, a missing key, a missing label and a missing CA ConfigMap each fail the reconcile and leave the existing ConfigMap and Deployment untouched.
- A userinfo, `http` or empty connection string with `auth` is rejected by the operator.
- Creating a missing Secret enqueues the shards that reference it.

Unit tests for the scheduler, against an `httptest.NewTLSServer`:

- The header is sent on every usage query, with basic auth, with `Bearer` and with a custom type.
- A rotated credential file and a rotated CA file are used on the next query.
- An unreadable file, a 401, a wrong CA and a cross-host redirect fail the fetch, increase the counter with the right reason, and do not stop the scheduler. A same-host redirect is followed.
- A configuration with `usageDBConfig.auth`, or with `auth` for the fake client, is rejected.
- The log and error output of `https://user:pass@host`, `https://TOKEN@host`, `https://host/?token=x`, `user:pass@host:9090` and `https://user:pass@host:badport` contains no credential.

One end-to-end case in the time-aware suite. The fixture is a second Prometheus that serves its API with native basic auth and TLS from a `--web.config.file`, with a certificate from a CA that the test generates. It federates the `kai_queue_allocated_*` series from the operator-managed Prometheus. A shard with `auth` and `tls.ca` points at it, and the test checks that usage reaches the scheduler. No authenticating proxy is involved.

## Rollout

1. `kai-scheduler/api`: the `Auth` and `TLS` types, `Validate()`, the URL check, and the `DeepCopy` fix with its test. A new tag.
2. `kai-scheduler/KAI-Scheduler`: bump the api module, the operator and scheduler changes above, the fetch failure counter, the regenerated SchedulingShard CRD, and a section in [`docs/time-based-fairshare/README.md`](../../../time-based-fairshare/README.md).
3. Separately, the status change described in [Status reporting](#status-reporting).
