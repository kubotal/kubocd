# v0.3.1

Core

- New Connections model, for typed inter-service wiring (see IMPLEMENTATION.md):
  - New CRDs: `Contract` (cluster), `Connection` (namespaced), `ClusterConnection` (cluster).
  - New `connectionRef` schema type, usable in package `schema.parameters` and `schema.context`.
  - New `exposes:` stanza in the package descriptor, rendered in the scope of the producer release.
  - Releases consuming a missing or not-ready connection are gated in a new `WAIT_CONNECTIONS` phase, and unblocked
    automatically when the connection becomes available.
  - Connections and ClusterConnections are validated against their Contract at admission (webhook) and at resolution
    time. Contracts themselves are validated at admission (values and secret schemas).
  - ClusterConnection `secretRef` carries an explicit `namespace` (required there, forbidden on a namespaced
    Connection).
  - The credentials of a connection are PROPAGATED in the namespace each consumer release deploys in
    (`spec.targetNamespace`, defaulted to the namespace of the Release object): a Pod only mounts Secrets of its own
    namespace. The resolved `secret.name` is the name of that local copy (`kubocd-conn-<connection>-<digest>`), and
    `secret.namespace` is that same namespace. The copy is kept alive by its consumer releases (deleted with the last of
    them, wherever they are declared), and follows the rotations of the source Secret.
  - Connections and ClusterConnections now have a controller. It checks that the referenced Secret exists and carries
    the keys declared by the Contract (`SecretValid` condition, which gates consumption), and probes the endpoint when
    the values carry a `host` and a `port` (`Reachable` condition and `status.lastProbeTime`, purely informative: an
    unreachable service does not put its consumers on hold).
  - Readiness of a connection is now an explicit AND over its gating conditions, each blocking only when it is present
    and not `True`.

- Generated HelmReleases carry an explicit CRD policy (`install.crds: Create`, `upgrade.crds: CreateReplace`). The Flux
  default on upgrade being `Skip`, no chart deployed by KuboCD used to see its CRDs updated.

- Empty entries are pruned from generated values object.

  ```
  global:
      stuff:
        {{ if .Parameters.myVar }}
        config:
          foo: bar
        {{ end }}
  ```

  result in empty string ("") if `.Parameters.myVar` is false

  Previously, was:

  ```
  global:
      stuff: null
  ```

CLI:

- On render command, the targetNamespace was not properly set in resulting 'manifests'. Fixed

Helm (`kubocd-crds`)

- The CRDs move out of `kubocd-ctrl/crds/` into a chart of their own, `kubocd-crds`, where they are regular templates.
  Helm only applies a `crds/` directory on the first install: a new CRD (here `contracts`, `connections`,
  `clusterconnections`) was never delivered by an upgrade, and the controller crashlooped on the missing kind. They
  could not simply become templates of `kubocd-ctrl`, which also carries resources of these kinds (`Config`,
  `Context`): Helm maps every object of a release before applying any of them, and the install fails with
  `no matches for kind "Config"`.

  Install and upgrade order becomes:

  ```
  helm upgrade --install kubocd-crds oci://<registry>/charts/kubocd-crds -n kubocd
  helm upgrade --install kubocd oci://<registry>/charts/kubocd-ctrl -n kubocd
  ```

  The CRDs carry `helm.sh/resource-policy: keep`: uninstalling `kubocd-crds` leaves them (and every Release of the
  cluster) in place.

  MIGRATION of an existing installation: the CRDs created by the previous `crds/` directory belong to nobody, and Helm
  refuses to import them. Hand them over to the new release once, before the first `helm install kubocd-crds`:

  ```
  for crd in releases contexts configs contracts connections clusterconnections; do
    kubectl label crd $crd.kubocd.kubotal.io app.kubernetes.io/managed-by=Helm --overwrite
    kubectl annotate crd $crd.kubocd.kubotal.io meta.helm.sh/release-name=kubocd-crds \
      meta.helm.sh/release-namespace=kubocd --overwrite
  done
  ```

# v0.3.0

Core

- A specific module name (`noname`) now allow the derivative components name to be build without the module name
  ([ref](https://www.kubocd.io/user-guide/140-under-the-hood/#naming_2))
- A mechanism to configure helmRelease deployment error has been implemented.
  ([ref](https://www.kubocd.io/user-guide/220-deployment-failure/))
- The `Release.spec.package.interval` is not mandatory anymore, with a default in global value.
- The `Release.spec.specPathByModule` attribute has bee removed, replaced by
  `Release.spec.moduleOverride[module].specPath`
  ([ref](https://www.kubocd.io/reference/510-release/#releasespecmoduleoverride)).
- Many default values are now configurable in a `config` resource
  ([ref](https://www.kubocd.io/reference/530-config/#configspec))

CLI

- Adding KCD*OCI*{REGISTRY}_USER and KCD_OCI_{REGISTRY}\_USER environment variable for alternate OCI registry
  authentification. ([ref](https://www.kubocd.io/user-guide/130-a-first-deployment/#package-build))
- When building a package with an helm chart from a Git repository, only charts related files are included (cf:
  https://helm.sh/docs/v3/topics/charts). A new `extraFilePrefixes` has been added to include other files if needed
  ([ref](https://www.kubocd.io/reference/500-package/#packagemodulesourcegit))
- A `helm dependency update` command is now performed during packaging for both local and git source.
- A new `kubocd dump config` has been added ([ref](https://www.kubocd.io/user-guide/180-kubocd-cli/#kubocd-dump-config))

Helm (`kubocd-ctrl` and `kubocd-wh`)

- Add `nodeSelector` and `tolerations`, to control deployment location.
- Add a `deployInControlPlane` shortcut, for cluster with standard layout.
- Change in `values.yaml` file layout: Configuration is now in `config.content` sub-element. And a `config.enabled` has
  been added. ([ref](https://www.kubocd.io/user-guide/170-context-and-config/#configuration-via-helm-chart))
