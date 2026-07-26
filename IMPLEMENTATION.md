# Connections model - implementation notes

## TL;DR

Typed inter-service wiring for KuboCD. Three new CRDs (`Contract`, `Connection`, `ClusterConnection`), a `connectionRef`
schema type usable in `schema.parameters` and `schema.context`, an `exposes:` stanza on the package descriptor, and a
resolution pre-pass in the Release controller with gating (`WAIT_CONNECTIONS`) and watch-based unblocking. All 8
acceptance criteria are covered by tests (unit, envtest, envtest webhook, extended envtest e2e). `make test` and
diff-scoped lint are green.

```
 Producer release                       Consumer release
 ----------------                       ----------------
 package.exposes:                       schema.parameters:
   values (templates) ------+             metadataDb: {type: connectionRef,
                            |                          contract: database-server}
        render in PRODUCER  |           schema.context:
        scope, validate     |             platform.connections.oidc: {type: connectionRef, ...}
        against Contract    v
                     [Connection CR]  <---- resolve, validate, substitute
                      ownerRef=release      |        (pre-pass, BEFORE rendering)
                      Ready=producer READY  v
                                        .Parameters.metadataDb.values.host
                                        .Parameters.metadataDb.secret.name
                                        .Context.platform.connections.oidc.values.issuerUri
```

Gating and unblocking:

```
 consumer reconcile -> resolve refs
     |                        |
     | missing / not ready    | all resolved+ready
     v                        v
 WAIT_CONNECTIONS         render modules -> HelmReleases
 (status.missingConnections)
     ^
     | watch Connection/ClusterConnection events
     +--- consumer store (in-memory, rebuilt on restart)
```

## Table of contents

- [What was implemented](#what-was-implemented)
- [Implementation choices](#implementation-choices)
- [How to run the tests](#how-to-run-the-tests)
- [Acceptance criteria mapping](#acceptance-criteria-mapping)
- [Known limitations](#known-limitations)

---

## What was implemented

New API types ([api/v1alpha1](api/v1alpha1)):

- `Contract` (cluster-scoped, no status): `spec.values` and `spec.secret` carry the schema of a connection class, fields
  directly under the node (KuboCD schema dialect, no `properties` wrapper at that level).
- `Connection` (namespaced) and `ClusterConnection` (cluster-scoped): `spec.contract` (required), `spec.description`,
  `spec.values` (final, non-secret values), `spec.secretRef`. `status.conditions` is only written by the controller (for
  connections created from `exposes`). No conditions at all = autonomous connection = always ready.

Schema dialect ([internal/kuboschema](internal/kuboschema)):

- New `connectionRef` type, de-sugared to a `oneOf` accepting a Connection name (string) or
  `{ref: {name, namespace?}, secretRef?: {name}}`. The contract name is preserved under the `x-kubocd-connection-ref`
  annotation.
- `CollectConnectionRefs` extracts the declarations (path, contract, required) from a de-sugared schema. Rejected inside
  arrays.
- Literal defaults on a `connectionRef` are rejected at package groom time: only a template evaluated against the
  Context is allowed.
- `ContractFieldsToSchema` de-sugars a Contract values/secret stanza into a closed (additionalProperties=false) object
  schema.

Package descriptor ([internal/kubopackage](internal/kubopackage)):

- `exposes:` stanza. The whole stanza is a single Go template rendered in the scope of the producer release (this is
  what removes the `| replace` placeholder tricks). It can be a plain list with templated values, or a templated string
  producing a list (one Connection per element of a parameter). Validation after rendering: contract required, k8s-valid
  names, unique names, at most one nameless expose.
- `PckContainer` collects the `connectionRef` declarations of both schemas.

Resolution engine ([internal/connections](internal/connections)):

- `Scope` carries the two namespaces of a release, distinct as soon as `spec.targetNamespace` is set: the namespace of
  the Release OBJECT, where connections are looked up, and the CONSUMER namespace, where the pods run. `ScopeOf` derives
  it, falling back to the namespace of the object when no target namespace is set.
- `ResolveForRelease`: collects all refs (parameters + declared context variables), resolves each one (Connection in the
  explicit namespace or the one of the Release object, fallback to ClusterConnection when no explicit namespace), checks
  contract identity, validates values against the Contract, computes the effective secret (reference override >
  connection `secretRef`) and substitutes the resolved object into copies of the parameters/context maps.
- A secret living outside the CONSUMER namespace is returned as a `SecretCopy` descriptor, and the resolved object points
  at the LOCAL copy: `SecretCopyName` derives its name from the connection key (`kubocd-conn-<name>-<digest>`), the
  digest disambiguating two connections sharing a name in distinct namespaces.
- Missing or not-ready targets are not errors: they are returned as `Waiting` entries plus the candidate watch keys, and
  gate the release.
- `ConsumerStore`: in-memory release -> consumed-connections index (same pattern as rolestore), feeding the watch
  handler.

Release controller ([internal/controller](internal/controller)):

- Resolution pre-pass inserted after parameters handling and BEFORE any module rendering. On waiting: phase
  `WAIT_CONNECTIONS`, `status.missingConnections`, event. Unblocking is watch-driven, plus a 30s safety requeue closing
  the lost-wakeup window (an event landing between the resolution read and the consumer-store registration would
  otherwise never re-trigger the release).
- Producer side: `handleExposedConnections` creates/updates the Connections (named `<release>` or `<release>-<name>`,
  label `kubocd.kubotal.io/release`, controller ownerReference), validates values against the Contract, prunes
  no-longer-exposed ones, and maintains the `Ready` condition from the producer readiness. Explicit deletion on release
  finalization (deterministic, in addition to ownerRef GC).
- Consumer side, credentials: `handleConnectionSecrets` copies each Secret which is not already in the CONSUMER
  namespace into it (name derived, consumers annotation, non-controller ownerReference when the copy shares the
  namespace of its release, source and content-digest annotations), and drops the copies the release no longer consumes.
  Run only once every connection is resolved, so the desired set is complete.
- Watches: `Owns(Connection)` + `Watches(Connection|ClusterConnection)` mapped through the consumer store, plus
  `Watches(Secret)` mapped either through the source-secret index (rotation) or the consumers of the copy (drift).
- Templated `connectionRef` defaults are rendered against the Context in `HandleParameters` (empty rendering = not set).
- The `render` CLI command resolves connections as well and dumps `exposes.yaml`.

Connection controller ([internal/controller/connection_controller.go](internal/controller/connection_controller.go)):

- One reconciler for both kinds (they share spec and status), fed by two controllers. `SecretValid` asserts that the
  Secret of `secretRef` exists and carries the keys the Contract declares required; `Reachable` is the outcome of a TCP
  probe of `host`/`port`, stamped with `status.lastProbeTime` and re-run on the requeue period.
- It never writes `Ready`: on an exposed Connection that condition belongs to the release controller, and two writers on
  a single condition would rewrite each other forever.

Webhook ([internal/webhook/v1alpha1](internal/webhook/v1alpha1)):

- Validating webhook for `Connection` and `ClusterConnection` (create, update): unknown Contract or non-conforming
  `spec.values` are rejected. Covers autonomous (hand-written) connections; controller-created ones are validated at
  rendering time and pass through.

Deployment artifacts: CRD manifests (`config/crd/bases`), samples (`config/samples`), RBAC markers, helm charts
(`kubocd-crds` CRDs, `kubocd-ctrl` RBAC, `kubocd-wh` RBAC + ValidatingWebhookConfiguration entries). The CRDs have
their own chart because Helm only applies a `crds/` directory on the first install, and because they cannot be plain
templates of `kubocd-ctrl`, which carries resources of these very kinds (see CHANGELOG for the migration).

## Implementation choices

Post-review hardening (adversarial review pass):

- Contracts are validated at admission (values AND secret schemas de-sugared), and the release controller watches
  Contracts (create/fix unblocks erroring releases immediately, not at backoff time).
- The webhook validators read Contracts through the API reader (no cache): a Contract created milliseconds before its
  first Connection is visible.
- connectionRef defaults: rejected on schema.context refs (the name always comes from the Context), and the
  templated-only rule is enforced at collection time too, closing the raw-`$schema` forgery bypass.
- The templated-default rendering deep-copies the merged parameters: the cached package DefaultParameters cannot be
  contaminated across releases.
- Exposed connection names are validated against the 63-character limit, and user-added labels on exposed Connections
  are preserved on update.

Ambiguous points resolved as follows (simplest option, documented):

- **Lookup order without explicit namespace**: Connection in the namespace of the Release OBJECT first (where the
  deployer declares the wiring, whatever the target namespace of the deployment), then ClusterConnection. An explicit
  `ref.namespace` skips the cluster fallback.
- **Context schema dialect**: `schema.context` keeps the existing package dialect (with `properties:` wrappers),
  consistent with `schema.parameters`. The Context resource itself carries plain data
  (`platform.connections.oidc: keycloak`).
- **Resolved object shape** substituted in the data model:
  `{name, namespace, contract, values: {...}, secret: {name, namespace}}`. `secret` is always present (empty name when
  none), so templates can use `.secret.name` unconditionally. `secret.namespace` is ALWAYS the CONSUMER namespace
  (`spec.targetNamespace`, defaulted to the namespace of the Release object), because a Pod only mounts Secrets of its
  own namespace: a consumer `secretRef` override is expected there, and anything else (Connection of another namespace,
  ClusterConnection `secretRef.namespace`, or simply a release deploying outside of its own namespace) is propagated as
  a local copy whose name is what `secret.name` carries. Integral numbers in values are normalized to int64 (no
  scientific notation in templates).
- **Ownership of the copies**: an ownerReference cannot cross namespaces, and a copy landing in the target namespace of
  a release declared elsewhere would be collected as an orphan if it carried one. So the bookkeeping is the
  `kubocd.kubotal.io/connection-secret-consumers` annotation (sorted `<namespace>/<name>` list), maintained on every
  copy, and completed by a NON-controller ownerReference on the consuming release when the copy shares its namespace.
  Several consumers, of several namespaces, may share a copy: it is deleted when the last of them lets it go. That
  annotation is indexed (`connectionSecretConsumerIndex`), which is what lets both the reconcile path and the finalizer
  ask for "the copies claiming this release" wherever they landed, and so collect a copy left in a FORMER target
  namespace without walking every Secret of the cluster.
- **A target namespace which does not exist yet is not an error**: with `spec.createNamespace`, that namespace is
  created by the very HelmRelease the reconcile has not reached yet, so failing the copy there would deadlock the
  release on something only its own continuation can produce. The copy is postponed, the reconcile goes on, and the
  release is requeued until the namespace shows up.
- **Connection names from exposes**: nameless expose -> `<release>`, named expose -> `<release>-<name>`. A single
  nameless expose is allowed.
- **Fatal vs retryable**: resolution errors (unknown contract, non-conforming values, contract mismatch) are retried
  with backoff rather than parked as fatal, because they are typically fixed by cluster-side changes (i.e creating the
  Contract) the controller has no watch on. Missing/not-ready connections are not errors at all: gating + watch.
- **Readiness of exposed Connections** is refreshed when the producer reconciliation reaches its end. If a producer
  degrades earlier in its pipeline (i.e WAIT_OCI), the Ready condition keeps its last value.
- **Secret KEYS are checked, values are not interpreted**: `Contract.spec.secret` declares the expected keys, and the
  connection controller verifies their presence (and copies the content around), but nothing ever looks at what a value
  contains.
- **`Reachable` does not gate consumption**: `ConnectionReady` is an explicit AND over `Ready` and `SecretValid` only.
  A probe crossing the network is the flakiest signal of the model; making it gate would put every consumer release of
  a busy cluster on hold at the first blip.
- **connectionRef inside arrays** is rejected (not supported in v1).
- **`.tool-versions` kubectl pin** bumped 1.34.0 -> 1.36.2: `make test` was failing on main (`verify-tool-versions`)
  since the k8s.io/\* deps moved to v0.36.
- **Pre-existing bug fixed in passing**: an odd key-value logging call in `release_helmrelease.go` panicked under zap
  dev mode as soon as a HelmRelease was unchanged (triggered by the new envtest harness).

## How to run the tests

```sh
make test        # codegen + fmt + vet + envtest setup + go test ./...
make lint        # full repo lint (has pre-existing findings on main)
go tool golangci-lint run --new-from-rev origin/main   # diff-only: clean
```

Test layout:

- `internal/kuboschema/connectionref_test.go` - de-sugaring, defaults, collection, contract schema (unit).
- `internal/kubopackage/expose_test.go` - exposes rendering in producer scope, templated list, validation (unit).
- `internal/connections/resolver_test.go` - resolution, precedence, gating outcomes, consumer store (unit, fake client).
- `internal/webhook/v1alpha1/connection_webhook_test.go` - admission validation (envtest + webhook server).
- `internal/controller/` - extended envtest harness: FluxCD CRDs (`test/crds/flux`, pinned to the go.mod versions), a
  simulator standing in for source-controller/helm-controller (`fluxsim_test.go`), fake package artifacts served over
  HTTP (`testpackage_test.go`), and the end-to-end specs (`connections_integration_test.go`). The scaffold-only release
  controller test was replaced by a real smoke test (`release_controller_test.go`).

## Acceptance criteria mapping

| #   | Criterion                                                                                          | Tests                                                                                   |
| --- | -------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------- |
| 1   | CRDs + admission webhook                                                                           | `connection_webhook_test.go` (valid, invalid, unknown contract, update, cluster-scoped) |
| 2   | exposes: child Connection, ownerRef, producer-scope values, GC, multi, templated list              | `connections_integration_test.go` ("Producer 'exposes' stanza") + `expose_test.go`      |
| 3   | connectionRef parameter resolution, secretRef precedence, clear errors                             | `resolver_test.go` + "Consumer resolution" specs                                        |
| 4   | schema.context substitution, raw variable untouched, required absent, templated default            | `resolver_test.go` + "Consumer resolution" specs                                        |
| 5   | Gating consumer until producer READY, automatic unblocking                                         | "Gating and end-to-end scenario" spec                                                   |
| 6   | Watch: connection change re-reconciles consumers                                                   | "Watch on consumed connections" spec + end of gating spec                               |
| 7   | Multi-instance: 2 releases -> 2 distinct Connections                                               | "Multiple instances of the same package" spec                                           |
| 8   | Full e2e: B before A, A READY -> B deploys with right values, connection change -> B re-reconciled | "Gating and end-to-end scenario" spec                                                   |

## Known limitations

- The consumer store is in-memory: on controller restart it is rebuilt as releases reconcile, so a connection event
  arriving in the tiny window before a consumer's first reconciliation would not fan out (the initial reconciliation
  itself covers the state anyway).
- envtest does not run the kube garbage collector, so release deletion also deletes owned Connections explicitly
  (finalizer path); in a real cluster the ownerReference GC would cover it anyway.
- `connectionRef` is not supported inside array items.
- The Ready condition of exposed Connections is also downgraded on early-exit reconciles of the producer (phase
  transitions), so it no longer goes stale on degradation. It is only refreshed on phase TRANSITIONS, not on every
  reconcile.
