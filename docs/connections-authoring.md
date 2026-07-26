# Authoring packages with Connections

## TL;DR

A package can PRODUCE connections (`exposes:` stanza, rendered in the producer release scope, one Connection object per
expose) and CONSUME them (`connectionRef` in `schema.parameters` for deployer choices, in `schema.context` for platform
choices). The controller resolves every reference BEFORE rendering your modules: your templates read final values
(`.Parameters.db.values.host`), never placeholders. Missing or not-ready targets gate the release (`WAIT_CONNECTIONS`)
and unblock automatically. Main pitfalls: a templated exposes list must be a block scalar, a release that exposes
connections must keep its name under 63 chars (label value), defaults on refs must be Context templates, and your CLI
must be built from a connections-aware branch.

## Table of contents

- [The model in 30 seconds](#the-model-in-30-seconds)
- [Producing: the exposes stanza](#producing-the-exposes-stanza)
- [Consuming: connectionRef parameters](#consuming-connectionref-parameters)
- [Consuming: schema.context references](#consuming-schemacontext-references)
- [Writing Contracts](#writing-contracts)
- [Gating and watches](#gating-and-watches)
- [Pitfalls checklist](#pitfalls-checklist)

---

## The model in 30 seconds

```
 PRODUCER package                      CONSUMER package
 ----------------                      ----------------
 exposes:                              schema.parameters:
   - contract: database-server          db: {type: connectionRef,
     values: {host: "{{ .Release... }}"}     contract: database-server}
        |                              schema.context:
        v  rendered in the                platform.connections.oidc:
 [Connection <release>-<name>]              {type: connectionRef, contract: oidc}
   ownerRef -> producer Release                  |
   Ready = producer readiness                    v resolved BEFORE rendering
        |                              .Parameters.db.values.host
        +----------- watch ----------> .Parameters.db.secret.name
                                       .Context.platform.connections.oidc.values.issuerUri
```

A `Contract` (cluster-scoped) types each class of connection. Connections are validated against it at admission
(webhook) and at resolution time.

## Producing: the exposes stanza

Two forms. A plain list, values templated in the PRODUCER release scope:

```yaml
exposes:
  - contract: database-server # name omitted: Connection named <release>
    values:
      host: "{{ .Release.metadata.name }}-rw.{{ .Release.spec.targetNamespace }}.svc.cluster.local"
      port: 5432
    secretRef: { name: "{{ .Release.metadata.name }}-creds" }
```

Or a templated STRING rendering to a list (one Connection per element of a parameter). It MUST be a block scalar,
`{{ range }}` directly under `exposes:` is not valid YAML:

```yaml
exposes: |
  {{- range .Parameters.databases }}
  - name: "{{ .name }}"
    contract: database-server
    values: { dbName: "{{ .name }}", ... }
    secretRef: { name: "{{ .passwordSecret }}" }
  {{- end }}
```

Rules and behavior:

- Connection name: `<release>` for the single nameless expose, `<release>-<name>` otherwise, capped at 253 characters
  (resource name). The RELEASE name itself must stay under 63 characters when the package exposes connections (it is the
  value of the release label). Names must be unique within the package.
- Values are FINAL: rendered in your scope, validated against the Contract before the Connection is created. No
  placeholders, no `| replace`.
- The Connection carries a controller ownerReference and the label `kubocd.kubotal.io/release: <release>`. It is
  garbage-collected with the release, and pruned when the expose disappears from the rendered list.
- Its `Ready` condition: True when the producer is READY, False on ERROR and at creation. Transient phases (upgrades)
  and SUSPENDED preserve the last state: consumers are not gated by a producer upgrade in flight.
- `secretRef` names a Secret in the release namespace. Its expected keys are documented by the Contract `secret` stanza
  (declarative only, content is never read by the controller).
- A pre-existing Connection with the same name that the release does not own puts the release in ERROR (no adoption).

## Consuming: connectionRef parameters

Functional wiring, chosen by the deployer:

```yaml
schema:
  parameters:
    properties:
      db: { type: connectionRef, contract: database-server, required: true }
```

The Release side accepts a name string or a ref object:

```yaml
parameters:
  db: my-postgres # string: resolved in the release ns, then ClusterConnection
  # or
  db:
    ref: { name: my-postgres, namespace: infra } # explicit namespace
    secretRef: { name: my-own-creds } # optional per-consumer override
```

Convention: use the string form by default, the object form only when you need a namespace or a secretRef override.

In your templates, the reference is the RESOLVED object:

```
{{ .Parameters.db.values.host }}      # values from the Connection, validated
{{ .Parameters.db.secret.name }}      # effective secret (override wins)
{{ .Parameters.db.secret.namespace }} # ALWAYS the namespace your pods run in
{{ .Parameters.db.name }} / .namespace / .contract
```

`secret.namespace` is always the namespace the workload is deployed in (`spec.targetNamespace` of the release, which
defaults to the namespace of the Release object), because a Pod cannot mount a Secret from another one. When the
credentials live elsewhere (a Connection of another namespace, a ClusterConnection, or simply a release deploying
outside of its own namespace), the controller COPIES the source Secret into that target namespace and hands you the
copy: `secret.name` is then `kubocd-conn-<connection>-<digest>`, a derived name, stable across reconciles. The copy
belongs to the consumer releases (deleted with the last of them) and follows the rotations of the source. Mount
`secret.name` as you would any local Secret, and never assume it is named like the source.

Two namespaces are at play, and only the first one is the release namespace:

- the Connection itself is looked up next to the RELEASE OBJECT (`metadata.namespace`), then as a ClusterConnection.
  This is where the deployer declares the wiring, whatever the target namespace.
- the Secret copy lands in the TARGET namespace, with the pods that mount it. It follows a change of
  `spec.targetNamespace`, and is removed from the namespace being left.

With `createNamespace: true`, that target namespace is created by the helm install itself, so it does not exist when
the copy is first attempted: the copy is simply postponed, and lands shortly after the namespace. A pod scheduled in
between reports `CreateContainerConfigError` until then.

Notes:

- Integral numbers in values arrive as integers (no scientific notation).
- A `default:` on a connectionRef must be a template evaluated against the Context (i.e
  `default: "{{ .Context.platform.connections.oidc }}"`). Literal defaults are rejected at build time: a package must
  never hardcode a target. A default rendering to an empty string means "not set".
- connectionRef is NOT supported inside arrays (v1 limitation): model 0..N needs as fixed slots for now.

## Consuming: schema.context references

Technical wiring, decided by the platform, NOT exposed as a parameter:

```yaml
schema:
  context:
    properties:
      platform:
        properties:
          connections:
            properties:
              oidc: { type: connectionRef, contract: oidc, required: true }
```

The Context resource only carries a NAME (`platform.connections.oidc: keycloak`). Declaring the field in
`schema.context` is the opt-in: the controller resolves the name and substitutes the resolved object, so your templates
read `.Context.platform.connections.oidc.values.issuerUri`. Without the declaration the variable stays a raw string.

- `required: true` + absent name or missing Connection = release in error or waiting BEFORE any rendering.
- No `default:` allowed here: the name always comes from the Context.
- The per-consumer credential (i.e an OAuth client) stays a regular parameter of your package: the provider comes from
  the platform, the client belongs to the instance.

## Writing Contracts

Fields sit directly under `values` / `secret` (no `properties` wrapper), and the schema is CLOSED (extra fields in
connection values are rejected):

```yaml
apiVersion: kubocd.kubotal.io/v1alpha1
kind: Contract
metadata: { name: database-server }
spec:
  values:
    engine: { type: string, required: true }
    host: { type: string, required: true }
    port: { type: integer, required: true }
  secret:
    username: { type: string, required: true }
    password: { type: string, required: true }
```

Contracts are validated at admission (both stanzas). Name the NEED of the consumer (the protocol it codes against), not
the implementation: `database-server`, `s3`, `oidc`, not `cnpg` or `seaweedfs`.

For hand-written connections: a namespaced Connection secret always lives in the Connection namespace
(`secretRef.namespace` forbidden). A ClusterConnection has no namespace, so its `secretRef.namespace` is required.

## Gating and watches

- A consumer whose reference is missing or not ready goes to `WAIT_CONNECTIONS` (visible in
  `status.missingConnections`), then unblocks automatically: the controller watches every connection of interest, with a
  30s safety requeue.
- Changing a consumed Connection re-reconciles its consumers (values change propagates to the rendered modules).
- Creating or fixing a Contract also re-triggers releases (Contract watch).
- Rotating the source Secret of a connection re-reconciles its consumers too, which refresh their local copy.

A connection is consumable when EVERY gating condition it carries holds:

- `Ready`: readiness of the producer release, on Connections published by an `exposes` stanza only.
- `SecretValid`: the Secret of `secretRef` exists and carries the keys the Contract declares required. Written on every
  connection, hand-written ones included: registering a provider whose credentials are absent gates it instead of
  breaking the consumer pods at mount time.

`Reachable` (result of a TCP probe of `host`/`port`, with `status.lastProbeTime`) is INFORMATIVE: an endpoint down for
a minute must not put every consumer release back on hold. Connections whose values carry no `host`/`port` are not
probed and show an empty column.

An autonomous Connection which no controller has reached yet carries no condition at all, and is ready by convention.

## Pitfalls checklist

- `exposes:` templated as a list = block scalar (`exposes: |`), not inline `{{ range }}` under the key.
- A release exposing connections must keep its NAME under 63 chars (label value limit). Connection names are capped
  at 253.
- The in-cluster service name of your chart is the HELM fullname, not the KuboCD release name: check the chart's
  fullname helper before writing `exposes` URLs (i.e the trino chart produces `<helm-release>-trino`).
- URLs in exposed values are FINAL: include scheme and port, and make sure they resolve identically for every consumer
  (in-cluster DNS vs ingress).
- `unknown field "exposes"` at build time means your `kubocd` CLI predates the connections format: rebuild it from the
  branch (`make build-kubocd`).
- `kubocd render` resolves connections against the live cluster: producers must exist and be ready, or rendering fails.
- Do not put per-instance assembly (catalogs, datasources, realm users...) in connection values: values are identical
  for every consumer. Per-instance data belongs to release parameters.
