# Provider development with Tilt

This directory contains a [Tilt](https://tilt.dev/) setup for developing
`provider-percona-server-mysql`. It installs the OpenEverest v2 core release that `go.mod`
requires and then builds and deploys this provider, with live-reload on every code change.

You do **not** need a local checkout of the OpenEverest core, unless `go.mod` requires a
commit of core `main` rather than a release (see below).

## Prerequisites

- [Docker](https://docs.docker.com/get-docker/)
- [kubectl](https://kubernetes.io/docs/tasks/tools/)
- [Helm](https://helm.sh/docs/intro/install/)
- [k3d](https://k3d.io/)
- [Tilt](https://docs.tilt.dev/install.html)

## Quick start

```bash
# 1. (Optional) configure the environment
cp dev/.env.example dev/.env

# 2. Create the local cluster and start Tilt
make dev-up
```

Tilt opens its dashboard at <http://localhost:10350>. Once everything is green:

- The Everest UI/API is available at <http://localhost:8080>
  (default credentials: `admin` / `admin`).
- Apply an example Instance to exercise the provider:

  ```bash
  kubectl apply -f examples/instance-example.yaml
  kubectl get instances -w
  ```

Edit any provider Go code and Tilt rebuilds the binary and live-updates the
running pod without recreating it.

To tear things down:

```bash
make dev-down      # stop Tilt (keeps the cluster)
make dev-destroy   # stop Tilt and delete the cluster
```

## Using a cluster you already have

`make dev-up` creates a local k3d cluster, which is what we recommend for day-to-day
work. Development itself only needs *a* cluster, though — kind, GKE, or a shared dev
cluster work just as well, and are often faster for multi-node testing. Skip
`make dev-up`, point Tilt at the context, and push images to a registry the cluster
can pull from:

```bash
cp dev/.env.example dev/.env   # set K8S_CONTEXT and DOCKER_REGISTRY_URL
tilt up -f dev/Tiltfile
```

## Configuration

All settings live in `dev/.env` (see `dev/.env.example`). Common options:

| Variable | Default | Description |
|----------|---------|-------------|
| `INSTALL_OPENEVEREST` | `true` | Install the released OpenEverest core. |
| `OPENEVEREST_VERSION` | _(the release in `go.mod`)_ | Core chart version to install. |
| `OPENEVEREST_HELM_REPO` | `https://openeverest.io/openeverest` | Helm repository of the core chart. |
| `OPENEVEREST_NAMESPACE` | `openeverest-system` | Namespace the OpenEverest core is installed into. |
| `PROVIDER_NAMESPACE` | `default` | Namespace for the provider + operator. |
| `ENABLE_SEAWEEDFS` | `false` | Deploy SeaweedFS + a `BackupStorage` CR for backups. |
| `K8S_CONTEXT` | _(unset)_ | Restrict Tilt to a specific Kubernetes context. |
| `DOCKER_REGISTRY_URL` | _(unset)_ | Push images here instead of the cluster's local registry. |

> **Note:** left unset, `OPENEVEREST_VERSION` is the core release that `go.mod`
> requires: Tilt reads the version of `github.com/openeverest/openeverest/api/v2`
> with `go list -m`, so bumping `go.mod` moves it too. To install another core
> release, set `OPENEVEREST_VERSION` in `dev/.env` or in the environment. Tilt
> stops if it can't read the version from `go.mod`, or if the version is not
> exact. Set it only to an exact version:
> v2 ships as pre-releases, which Helm's default "latest" resolution skips — it
> would install v1, whose CRDs a v2 provider cannot use. A range such as
> `>=2.0.0-0 <3.0.0` does not help either: SemVer sorts pre-release labels
> alphabetically, so `2.0.0-dev.4` ranks above `2.0.0-rc.1`.
>
> While `go.mod` requires a commit of core `main` (a pseudo-version) rather than a
> release, no published chart or image is that core, and no released core serves
> this provider: the chart's stamp is a development value, such as
> `2.0.0-alpha.2.next`, and the chart refuses to install on a release. Tilt then
> stops and asks you to run the core from that commit (`make openeverest-ref`
> prints it), as described below.

## Developing the core and the provider together

When you need to test against a locally built core (not a release), run two
Tilt instances against the same cluster:

1. In the **openeverest** core repo, check out the commit `make openeverest-ref`
   prints when `go.mod` requires one, and start the core dev environment
   (`make dev-up`). It manages `openeverest-system` and the core CRDs.
2. In this repo, start the provider Tilt instance on a different port with the
   core installation disabled:

   ```bash
   INSTALL_OPENEVEREST=false tilt up -f dev/Tiltfile --port 10351
   ```

The two instances manage disjoint Kubernetes objects, so they run side by side
without conflicting. With `INSTALL_OPENEVEREST=false`, the OpenEverest core
CRDs are expected to already exist in the cluster (installed by the core Tilt
instance).
