# Changelog

All notable changes to the **VirtFoundry operator** are documented here.

Format based on [Keep a Changelog](https://keepachangelog.com/). Versioning aligned with [virtfoundry/helm-charts](https://github.com/virtfoundry/helm-charts/blob/main/docs/project/versioning.md).

## [Unreleased]

### Fixed

- `--node-local-dns` lets tenant pods resolve names on clusters with NodeLocal DNSCache. Before, CDI image imports failed there with a DNS timeout.

### Added

- `LoadBalancer` and `TargetGroup` CRDs. The operator owns a `type=LoadBalancer` Service and one EndpointSlice per listener.
- Tenant namespaces get the CDI importer egress NetworkPolicy, previously created by the API.
- SSH relay: a VM on a tenant network with SSH exposed now answers on every node ([core#299](https://github.com/virtfoundry/core/issues/299)). Before, only its own node reached it. The operator runs one small pod per exposed VM and points the SSH Service at it. The `Instance` condition `SSHReachable` says whether it works and why not. Needs a chart with the pod permissions and `VIRTFOUNDRY_RELAY_IMAGE`; without that variable SSH goes straight to the VM, as before.
- `spec.tags` on `Disk`, `DiskSnapshot`, `InstanceSnapshot`, `SSHKey`, `User`, `Role` and `APIKey`, as already on `Instance`, `Network`, `SecurityGroup` and `VPC`.

## [0.13.0] - 2026-11-13

### Fixed

- Isolated `Network` NADs use one bridge per tenant (`vfb` + 8 hex of the namespace hash), a CNI network name of `<namespace>-<name>` (one IPAM scope per tenant), and `isGateway` + `ipMasq` so VMs keep egress. Before, all tenants shared `virtfoundry-br0` and could reach each other ([#79](https://github.com/virtfoundry/operator/pull/79)).

### Changed

- Version aligned with the VirtFoundry 0.13.0 release.

## [0.12.0] - 2026-10-16

### Added

- `spec.tags` on `Instance`, `VPC`, `Network` and `SecurityGroup`. A free-form list of user labels persisted on the CR so the REST API and UI can round-trip resource tags. Previously the field did not exist in the schema, so control-plane writes of `spec.tags` were rejected by strict field validation (core#256).

### Changed

- The Helm chart is no longer kept in this repository. The only copy is `charts/virtfoundry-operator` in [virtfoundry/helm-charts](https://github.com/virtfoundry/helm-charts). `make verify-chart-rbac` checks that chart (sibling checkout or a clone of helm-charts main) against the ClusterRole generated from the kubebuilder markers. To add a permission, add the rule to the chart first, then the marker here.

## [0.11.3] - 2026-10-07

### Changed

- Version aligned with the VirtFoundry 0.11.3 release (no code change in this repository).

## [0.11.2] - 2026-10-07

### Changed

- Chart / image pins aligned with core **0.11.2**. No code changes.

## [0.11.1] - 2026-10-07

### Changed

- Dependency updates: Go modules, builder image Go 1.27, GitHub Actions.
- Chart / image pins aligned with core **0.11.1**.

## [0.11.0] - 2026-10-07

### Changed

- **Breaking:** the `virtfoundry-operator` chart no longer ships `crds/`. Install the CRDs with the `virtfoundry-crds` chart from [helm-charts](https://github.com/virtfoundry/helm-charts) first (`helm.sh/resource-policy: keep`, upgraded by `helm upgrade`). `config/crd/bases` stays the source of truth and the CRD chart syncs from it. Existing clusters adopt their CRDs first: see [CRDs and upgrades](https://virtfoundry.github.io/helm-charts/docs/guide/crds/).
- Chart / image pins aligned with core **0.11.0**.

## [0.10.0] - 2026-10-06

### Added

- CRD validation allows `ghcr.io/virtfoundry/` containerDisk images (VKS node image).

### Security

- CodeQL, Scorecard, Dependabot (grouped monthly) and dependency review.

### Changed

- Chart / image pins aligned with core **0.10.0**.

## [0.9.0] - 2026-10-01

### Added

- NetworkReconciler → Multus NAD for isolated networks.
- Instance `sshKeyRefs` injected into cloud-init; `cloudInitUserData` + `cloudInitSecretRef`.
- Instance CreateOrUpdate converges NICs and TemplateRef/image (+ cloud-init) on existing VMs (not only powerState).
- CI pins operator digest to argo-homelab after image push.

### Security

- VAP admits Template container images; deny kubevirt mutate outside tenant ns.
- KubeVirt mutate split to per-tenant RoleBinding (`*-kubevirt-mutate`); ClusterRole monitor-only.
- Gate `dedicatedCPU` via platform-owned Offering label (coordinates core Offering stamp).
- Fail reconcile without template instead of cirros default.
- CI fails when Helm ClusterRole drifts from kubebuilder markers.

### Changed

- Release alignment with core/helm-charts **0.9.0**.

## [0.8.0] - 2026-09-28

### Changed

- Release alignment with core/helm-charts **0.8.0** (no operator functional change).

## [0.7.3] - 2026-09-25

### Changed

- Release alignment with core/helm-charts **0.7.3** (no operator functional change).

## [0.7.2] - 2026-09-25

Security release: tenant isolation, ContainerDisk image allowlist, CR admission bounds, least-privilege RBAC.

### Added

- Tenant reconcile ensures PSA (`privileged`), default-deny NetworkPolicy
  (`virtfoundry-default-deny`), ResourceQuota, and LimitRange in tenant namespaces
- Instance Multus/VPC NIC wiring from `spec.nics` → Network status NAD
- ContainerDisk image allowlist on Instance reconcile (`quay.io/containerdisks/`,
  `quay.io/kubevirt/` by default; override via
  `VIRTFOUNDRY_ALLOWED_CONTAINER_IMAGE_PREFIXES` / chart `imageAllowlist.prefixes`)

### Changed

- **Breaking:** Instance no longer attaches KubeVirt pod network (masquerade) by
  default. Set `spec.nics` or annotate `virtfoundry.io/allow-pod-network=true`
- Instance reconcile refuses namespaces that are not labelled VirtFoundry tenants
- Instance reconcile refuses Template images outside the ContainerDisk allowlist
  (HTTP(S) URLs must use the ISO/CDI path)

## [0.7.1] - 2026-09-04

### Changed

- Chart and default image tag aligned with VirtFoundry `0.7.1` (no functional operator changes)

## [0.7.0] - 2026-09-02

First tagged operator release (no separate `v0.6.0` tag was ever published).

### Added

- `virtfoundry.io/v1alpha1` CRDs (Tenant, Instance, VPC, Network, Disk, IAM, …)
- **Tenant** controller — tenant namespace reconciliation
- **Instance** controller — KubeVirt VM status sync to Instance CR status
- Helm chart packaging via [virtfoundry/helm-charts](https://github.com/virtfoundry/helm-charts) (`ghcr.io/virtfoundry/operator:0.7.0`)

### Known gaps (post-0.7.0)

- Full infra controllers (VPC, Network, Disk, Instance create/delete)
- CI image publish + digest write-back to homelab Argo values

[0.7.3]: https://github.com/virtfoundry/operator/compare/v0.7.2...v0.7.3
[0.7.2]: https://github.com/virtfoundry/operator/compare/v0.7.1...v0.7.2
[0.7.1]: https://github.com/virtfoundry/operator/compare/v0.7.0...v0.7.1
[0.7.0]: https://github.com/virtfoundry/operator/releases/tag/v0.7.0
