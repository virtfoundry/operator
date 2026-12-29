# VirtFoundry Operator

Kubernetes operator for VirtFoundry private cloud (`virtfoundry.io` CRDs).

Canonical desired state lives in Custom Resources. The REST API and UI in
[virtfoundry/core](https://github.com/virtfoundry/core) are optional clients of
that API (adoption / GitOps-friendly layer).

## Controllers (v1alpha1)

| Kind | Reconciler | Notes |
|------|------------|-------|
| Tenant | Namespace + isolation + status | Creates `virtfoundry-tenant-{slug}` with PSA, default-deny NetworkPolicy, ResourceQuota, LimitRange |
| Instance | KubeVirt VM + status sync | Writes VM/VMI status; Multus/VPC NICs by default (pod network opt-in only) |

Other kinds (VPC, Network, Disk, Instance create/delete) are defined as CRDs; controllers are planned per [core design spec](https://github.com/virtfoundry/core/blob/main/docs/superpowers/specs/2026-09-01-crd-operator-design.md).

### Tenant namespace safety

`spec.slug` must be unique across Tenants. The controller indexes `.spec.slug`
and marks colliding Tenants `Failed` (terminal) so they never share or wipe a
namespace. Admission-time uniqueness is deferred to validating webhooks
(follow-up #26).

The reconciler only writes to `virtfoundry-tenant-{slug}` namespaces that carry
`virtfoundry.io/tenant={slug}` and either no controller ownerRef (adopted once)
or an ownerRef pointing at that Tenant. Deletes require label **and** a matching
controller ownerRef. Anything else — system namespaces, unlabelled namespaces,
another Tenant's namespace, label-only legacy namespaces — is refused, and the
Tenant reports `status.phase: Failed` (or drops its finalizer on delete) instead
of adopting or wiping it.

The chart adds a matching cluster-side guard: `namespaceGuard.enabled` (default
`true`) installs a ValidatingAdmissionPolicy that denies the operator
ServiceAccount any Namespace `DELETE` outside that set. It renders only on
clusters serving `admissionregistration.k8s.io/v1` policies (Kubernetes >= 1.30).

### KubeVirt VM/VMI guard

`kubevirtGuard.enabled` (default `true`) installs a ValidatingAdmissionPolicy
that denies the operator ServiceAccount CREATE/UPDATE/DELETE on
`kubevirt.io` VirtualMachines and VirtualMachineInstances outside
`virtfoundry-tenant-*`. The manager ClusterRole is monitor-only on KubeVirt;
mutate is granted per tenant via RoleBinding to `*-kubevirt-mutate` (issue
[#28](https://github.com/virtfoundry/operator/issues/28)). The VAP remains
defense-in-depth if RoleBindings are minted outside tenant namespaces.

### CR admission (Instance / Offering / Template)

`crAdmission.enabled` (default `true`) installs a ValidatingAdmissionPolicy that:

- Rejects `Instance` CREATE/UPDATE outside `virtfoundry-tenant-*`
- Rejects `Offering` with CPU outside `1..256` or `memoryMi` outside `64..1048576`
- Rejects `Template` with `sourceType: container` whose `spec.image` is empty,
  HTTP(S), or outside the ContainerDisk allowlist (`imageAllowlist.prefixes`,
  default `quay.io/containerdisks/` + `quay.io/kubevirt/`)

Offering bounds are also in the CRD OpenAPI schema. The Instance reconciler
refuses out-of-namespace Instances, out-of-bounds Offerings, and unlisted
Template images with `status.phase: Failed` (defense in depth when VAP is
unavailable). Quantity parsing never uses `resource.MustParse` on guest
CPU/memory. ISO Templates are not subject to the container allowlist at
admission (CDI import path).

**Still open in [#26](https://github.com/virtfoundry/operator/issues/26):**

- Validating webhooks + cert-manager + Helm `:9443` (including admission-time slug uniqueness)
- Broader privileged KubeVirt feature rejection at admission

The manager no longer starts an empty webhook TLS server.

### Tenant isolation defaults

On every successful Tenant reconcile the operator also ensures:

| Object | Name | Purpose |
|--------|------|---------|
| PSA labels | `pod-security.kubernetes.io/{enforce,audit,warn}=privileged` | Required for KubeVirt virt-launcher |
| NetworkPolicy | `virtfoundry-default-deny` | Default-deny ingress/egress; allow DNS to kube-system, same-namespace, `kubevirt`/`cdi` namespaces, and TCP 80/443 for containerDisk/CDI pulls |
| NetworkPolicy | `virtfoundry-ssh-relay-ingress` | Accept TCP 2222 from any source, on SSH relay pods only |
| ResourceQuota | `virtfoundry-default` | Caps pods, CPU/memory requests+limits, PVCs, Services |
| LimitRange | `virtfoundry-default` | Sensible container default request/limit/max |

Isolated `Network` NADs use one Linux bridge per tenant (`vfb` + 8 hex of the namespace hash), a CNI network name of `<namespace>-<name>`, and `isGateway` + `ipMasq`, so tenants never share an L2 domain.

### SSH relay

A tenant network exists only on the node that runs the VM, so a NodePort that
points at the VM answers on that node at most. For each VM with SSH exposed (a
Service labelled `virtfoundry.io/vm-ssh`, created by the API and owned by the
`Instance`) the operator runs a relay pod on the node of the VM, with one interface
in the cluster network and one in the tenant network, and sends the Service to it.

- The relay is this same image (`/manager relay 2222=<vm-ip>:22`), set by the chart
  in `VIRTFOUNDRY_RELAY_IMAGE`. Empty disables it: SSH
  goes straight to the VM. Relays that already exist stay: delete the pods labelled
  `virtfoundry.io/ssh-relay` by hand, also after a rollback to an older operator.
- It uses 1 pod, 10m CPU and 32Mi of the tenant quota, and 1 address of the network.
- It is replaced when the VM gets another node or IP, and removed while the VM is
  stopped. The port does not change.
- An operator upgrade does not replace running relays, so open sessions survive.
  A relay gets the new image at the next start of its VM.
- The guest sees the address of the relay, not of the client.
- Nodes need the `tuning` CNI plugin (part of the standard CNI plugins), which turns
  IP forwarding off in the relay.
- `kubectl get instance <vm> -o jsonpath='{.status.conditions}'` shows
  `SSHReachable` and, when false, the reason.

VMs on a public, shared or pod network get no relay.

### Instance namespaces

Instance reconcile only runs in namespaces labelled `virtfoundry.io/tenant` under
the `virtfoundry-tenant-*` prefix. Guest VMs do **not** get the KubeVirt pod
network (masquerade) by default — attach Multus/VPC networks via `spec.nics`, or
opt in with annotation `virtfoundry.io/allow-pod-network=true` (breaking change
vs ≤0.7). ContainerDisk images must match the allowlist (`quay.io/containerdisks/`,
`quay.io/kubevirt/` by default; chart `imageAllowlist.prefixes` /
`VIRTFOUNDRY_ALLOWED_CONTAINER_IMAGE_PREFIXES`). `dedicatedCPU` /
KubeVirt `DedicatedCPUPlacement` is applied only when the referenced Offering
is labelled `virtfoundry.io/platform-owned=true` (issue #23); otherwise
`Offering.spec.dedicatedCPU` and `Instance.spec.dedicatedCPU` are ignored.

### Instance → VirtualMachine CreateOrUpdate (issue #37)

On existing VMs the reconciler converges:

| Instance field | KubeVirt target |
|----------------|-----------------|
| `powerState` | `spec.runStrategy` |
| `nics` (+ Network status NAD) | `template.spec.networks` + `domain.devices.interfaces` |
| `templateRef` / Template image | managed `containerdisk` volume image |
| `cloudInitSecretRef` / legacy `cloudInitUserData` + Template + `sshKeyRefs` | managed `cloudinitdisk` userdata (Secret preferred) |

Managed volumes (`containerdisk`, `cloudinitdisk`) are replaced by name; foreign
volumes (e.g. future PVC disks) are preserved and managed orphans are dropped.

**Still create-time only (not converged on update):** Offering CPU/memory
requests, `dedicatedCPU` domain placement, and full VMI template label rewrite.

## Develop

```bash
make generate manifests
make test
make build
```

## Install (kind)

```bash
kind create cluster --name virtfoundry-op
make install
make deploy IMG=virtfoundry-operator:dev
# or for local iterate:
make run
kubectl apply -f config/samples/virtfoundry_v1alpha1_tenant.yaml
kubectl get vf-tenant
```

## NodeLocal DNSCache

Tenant namespaces only allow DNS to the `kube-dns` pods. If pods on your cluster resolve through NodeLocal DNSCache (the Kubespray default), set `--node-local-dns`. It opens port 53 from tenant pods to any destination.

## License

Apache-2.0 — see [LICENSE](LICENSE) and [NOTICE](NOTICE).

## Governance

[GOVERNANCE.md](GOVERNANCE.md) · [MAINTAINERS.md](MAINTAINERS.md) · [CONTRIBUTING.md](CONTRIBUTING.md) · [SECURITY.md](SECURITY.md) · [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)
