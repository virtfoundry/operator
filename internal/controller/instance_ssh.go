/*
Copyright 2026 The VirtFoundry Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/
package controller

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	virtfoundryv1alpha1 "github.com/virtfoundry/operator/api/v1alpha1"
)

// SSH exposure. The API creates a NodePort Service owned by the Instance; the
// operator decides where it goes. A tenant network exists only on the node of the
// VM, and replies that leave through its bridge skip the cluster CNI, so the
// Service points at a relay pod on that node with a leg in each network.
const (
	labelVMSSH            = "virtfoundry.io/vm-ssh" // set by the API on the Service
	labelSSHRelay         = "virtfoundry.io/ssh-relay"
	conditionSSHReachable = "SSHReachable"
	sshPortName           = "ssh"
	sshPort               = 22
	relayPort             = 2222
)

// Create and delete come from the per-tenant RoleBinding, like the VM verbs.
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch

// syncLiveSSH runs syncSSH with what KubeVirt reports now. The outcome is in the
// condition, so a failure does not stop the rest of the reconcile.
func (r *InstanceReconciler) syncLiveSSH(ctx context.Context, inst *virtfoundryv1alpha1.Instance, kvName string) {
	vmi := &kubevirtv1.VirtualMachineInstance{}
	err := client.IgnoreNotFound(r.Get(ctx, client.ObjectKey{Namespace: inst.Namespace, Name: kvName}, vmi))
	if err == nil {
		err = r.syncSSH(ctx, inst, vmi, preferGuestIP(vmi.Status.Interfaces))
	}
	if err != nil {
		logf.FromContext(ctx).Error(err, "Failed to sync SSH exposure")
	}
}

// syncSSH points the SSH Service of inst at the VM, through a relay when the VM is
// on a tenant network, and records the result as a condition. The caller persists
// the status. ip is empty while the VM is not running.
func (r *InstanceReconciler) syncSSH(ctx context.Context, inst *virtfoundryv1alpha1.Instance, vmi *kubevirtv1.VirtualMachineInstance, ip string) error {
	svc, err := r.sshService(ctx, inst)
	if err != nil {
		return err
	}
	cond, err := r.syncSSHTarget(ctx, inst, svc, vmi, ip)
	switch {
	case err != nil:
		if svc != nil { // the address of a lost relay can go to another pod
			err = errors.Join(err, r.pointSSH(ctx, svc, "", relayPort))
		}
		cond = metav1.Condition{Status: metav1.ConditionFalse, Reason: "RelayFailed", Message: err.Error()}
	case svc == nil:
		meta.RemoveStatusCondition(&inst.Status.Conditions, conditionSSHReachable)
		return nil
	}
	cond.Type, cond.ObservedGeneration = conditionSSHReachable, inst.Generation
	meta.SetStatusCondition(&inst.Status.Conditions, cond)
	return err
}

// sshService returns the SSH Service of this very Instance. One left by an earlier
// VM with the same name has another owner UID, and nobody asked to expose this VM.
func (r *InstanceReconciler) sshService(ctx context.Context, inst *virtfoundryv1alpha1.Instance) (*corev1.Service, error) {
	list := &corev1.ServiceList{}
	if err := r.List(ctx, list, client.InNamespace(inst.Namespace), client.HasLabels{labelVMSSH}); err != nil {
		return nil, err
	}
	for i := range list.Items {
		if !list.Items[i].DeletionTimestamp.IsZero() {
			continue
		}
		for _, o := range list.Items[i].OwnerReferences {
			if o.UID == inst.UID {
				return &list.Items[i], nil
			}
		}
	}
	return nil, nil
}

func (r *InstanceReconciler) syncSSHTarget(
	ctx context.Context,
	inst *virtfoundryv1alpha1.Instance,
	svc *corev1.Service,
	vmi *kubevirtv1.VirtualMachineInstance,
	ip string,
) (metav1.Condition, error) {
	var network *virtfoundryv1alpha1.Network
	if svc != nil && ip != "" && r.RelayImage != "" {
		var err error
		if network, err = r.tenantNetwork(ctx, inst.Namespace, vmi, ip); err != nil {
			return metav1.Condition{}, err
		}
	}
	var relay *corev1.Pod
	if r.RelayImage != "" {
		var err error
		if relay, err = r.ensureRelay(ctx, inst, network, vmi, ip); err != nil {
			return metav1.Condition{}, err
		}
	}
	switch {
	case svc == nil:
		return metav1.Condition{}, nil // its EndpointSlice goes with it.
	case ip == "":
		return metav1.Condition{Status: metav1.ConditionFalse, Reason: "NoIP", Message: "the VM has no IP address"},
			r.pointSSH(ctx, svc, "", sshPort)
	case network == nil:
		return metav1.Condition{Status: metav1.ConditionTrue, Reason: "Direct", Message: "SSH goes straight to the VM"},
			r.pointSSH(ctx, svc, ip, sshPort)
	case !podReady(relay):
		return metav1.Condition{Status: metav1.ConditionFalse, Reason: "RelayPending", Message: podPendingMessage(relay)},
			r.pointSSH(ctx, svc, "", relayPort)
	}
	return metav1.Condition{Status: metav1.ConditionTrue, Reason: "RelayReady", Message: "SSH goes through " + relay.Name},
		r.pointSSH(ctx, svc, relay.Status.PodIP, relayPort)
}

// tenantNetwork returns the isolated Network that gave the VM its ip, or nil when
// ip belongs to a public, shared or pod network.
func (r *InstanceReconciler) tenantNetwork(ctx context.Context, ns string, vmi *kubevirtv1.VirtualMachineInstance, ip string) (*virtfoundryv1alpha1.Network, error) {
	for _, iface := range vmi.Status.Interfaces {
		if iface.IP != ip {
			continue
		}
		for _, n := range vmi.Spec.Networks {
			if n.Name != iface.Name || n.Multus == nil {
				continue
			}
			// The NAD of an isolated Network has its name and namespace.
			network := &virtfoundryv1alpha1.Network{}
			err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: n.Multus.NetworkName}, network)
			if err != nil || network.Spec.NetworkType != networkTypeIsolated {
				return nil, client.IgnoreNotFound(err)
			}
			return network, nil
		}
	}
	return nil, nil
}

// ensureRelay keeps one relay for the VM, or none when network is nil, and returns
// it once it exists. The pod name carries what the relay depends on, so another
// node or IP means another pod. The image is left out: an operator upgrade must
// not close open sessions, and the next start of the VM picks it up.
func (r *InstanceReconciler) ensureRelay(
	ctx context.Context,
	inst *virtfoundryv1alpha1.Instance,
	network *virtfoundryv1alpha1.Network,
	vmi *kubevirtv1.VirtualMachineInstance,
	ip string,
) (*corev1.Pod, error) {
	name := ""
	if network != nil {
		sum := sha256.Sum256([]byte(vmi.Status.NodeName + "/" + network.Name + "/" + ip))
		name = fmt.Sprintf("%s-ssh-relay-%x", inst.Name, sum[:4])
	}
	pods := &corev1.PodList{}
	if err := r.List(ctx, pods, client.InNamespace(inst.Namespace), client.HasLabels{labelSSHRelay}); err != nil {
		return nil, err
	}
	var current *corev1.Pod
	for i := range pods.Items {
		p := &pods.Items[i]
		if !metav1.IsControlledBy(p, inst) {
			continue
		}
		if p.Name == name && p.Status.Phase != corev1.PodFailed && p.Status.Phase != corev1.PodSucceeded {
			current = p
			continue
		}
		if err := r.Delete(ctx, p); client.IgnoreNotFound(err) != nil {
			return nil, err
		}
	}
	if network == nil || current != nil {
		return current, nil
	}
	if err := r.ensureRelayNAD(ctx, network); err != nil {
		return nil, err
	}
	pod := relayPod(name, r.RelayImage, network, vmi, ip)
	if err := controllerutil.SetControllerReference(inst, pod, r.Scheme); err != nil {
		return nil, err
	}
	// It can exist when the cache is behind; its next event brings us back.
	return nil, client.IgnoreAlreadyExists(r.Create(ctx, pod))
}

func relayPod(name, image string, network *virtfoundryv1alpha1.Network, vmi *kubevirtv1.VirtualMachineInstance, ip string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: network.Namespace,
			Labels:    map[string]string{labelManagedBy: managedByOperator, labelSSHRelay: annotationTruthy},
			Annotations: map[string]string{
				"k8s.v1.cni.cncf.io/networks": relayNADName(network),
			},
		},
		Spec: corev1.PodSpec{
			AutomountServiceAccountToken: ptr(false),
			EnableServiceLinks:           ptr(false),
			Tolerations:                  vmi.Spec.Tolerations,
			// The tenant bridge that reaches the VM exists only on its node.
			Affinity: &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{
					MatchFields: []corev1.NodeSelectorRequirement{{
						Key: metav1.ObjectNameField, Operator: corev1.NodeSelectorOpIn, Values: []string{vmi.Status.NodeName},
					}},
				}}},
			}},
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot:   ptr(true),
				RunAsUser:      ptr(int64(65532)),
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			},
			Containers: []corev1.Container{{
				Name:    "relay",
				Image:   image,
				Command: []string{"/manager", "relay", fmt.Sprintf("%d=%s:%d", relayPort, ip, sshPort)},
				Ports:   []corev1.ContainerPort{{Name: sshPortName, ContainerPort: relayPort}},
				SecurityContext: &corev1.SecurityContext{
					AllowPrivilegeEscalation: ptr(false),
					ReadOnlyRootFilesystem:   ptr(true),
					Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
				},
				// Counted in the tenant quota; the LimitRange defaults are far higher.
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("10m"),
						corev1.ResourceMemory: resource.MustParse("32Mi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("200m"),
						corev1.ResourceMemory: resource.MustParse("64Mi"),
					},
				},
			}},
		},
	}
}

// RelayPodSelector matches the relay pods of every tenant.
func RelayPodSelector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{labelSSHRelay: annotationTruthy})
}

func relayNADName(network *virtfoundryv1alpha1.Network) string { return network.Name + "-relay" }

// ensureRelayNAD writes the second NAD of network, for relays.
func (r *InstanceReconciler) ensureRelayNAD(ctx context.Context, network *virtfoundryv1alpha1.Network) error {
	config, err := buildRelayNADConfig(network.Namespace+"-"+network.Name, bridgeForNamespace(network.Namespace), network.Spec.CIDR)
	if err != nil {
		return err
	}
	nad := &unstructured.Unstructured{}
	nad.SetGroupVersionKind(nadGVK)
	nad.SetNamespace(network.Namespace)
	nad.SetName(relayNADName(network))
	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, nad, func() error {
		if nad.GetResourceVersion() != "" && !metav1.IsControlledBy(nad, network) {
			return fmt.Errorf("NAD %s/%s belongs to something else, refusing overwrite", nad.GetNamespace(), nad.GetName())
		}
		nad.SetLabels(map[string]string{labelManagedBy: managedByOperator})
		if err := unstructured.SetNestedField(nad.Object, config, "spec", "config"); err != nil {
			return err
		}
		return controllerutil.SetControllerReference(network, nad, r.Scheme)
	})
	return err
}

// pointSSH sends the Service to ip:port, or nowhere when ip is empty.
func (r *InstanceReconciler) pointSSH(ctx context.Context, svc *corev1.Service, ip string, port int32) error {
	slice := &discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Name: svc.Name, Namespace: svc.Namespace}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, slice, func() error {
		slice.Labels = map[string]string{discoveryv1.LabelServiceName: svc.Name, labelManagedBy: managedByOperator}
		slice.AddressType = discoveryv1.AddressTypeIPv4
		slice.Ports = []discoveryv1.EndpointPort{{Name: ptr(sshPortName), Port: ptr(port), Protocol: ptr(corev1.ProtocolTCP)}}
		slice.Endpoints = nil
		if ip != "" {
			slice.Endpoints = []discoveryv1.Endpoint{{
				Addresses:  []string{ip},
				Conditions: discoveryv1.EndpointConditions{Ready: ptr(true)},
			}}
		}
		return controllerutil.SetOwnerReference(svc, slice, r.Scheme)
	})
	return err
}

func podReady(p *corev1.Pod) bool {
	if p == nil || !p.DeletionTimestamp.IsZero() || p.Status.PodIP == "" {
		return false
	}
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

func podPendingMessage(p *corev1.Pod) string {
	if p == nil {
		return "the relay pod is being created"
	}
	for _, s := range p.Status.ContainerStatuses {
		if w := s.State.Waiting; w != nil {
			return fmt.Sprintf("relay pod %s: %s %s", p.Name, w.Reason, w.Message)
		}
	}
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
			return fmt.Sprintf("relay pod %s: %s %s", p.Name, c.Reason, c.Message)
		}
	}
	return "relay pod " + p.Name + " is starting"
}

const relayIngressPolicyName = "virtfoundry-ssh-relay-ingress"

// relayIngressPolicySpec opens the relays to any source, as a NodePort is. The rule
// has no peers on purpose: a connection that enters through another node arrives
// with a node address, which Cilium matches with no ipBlock, not even 0.0.0.0/0.
func relayIngressPolicySpec() networkingv1.NetworkPolicySpec {
	return networkingv1.NetworkPolicySpec{
		PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{labelSSHRelay: annotationTruthy}},
		PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		Ingress: []networkingv1.NetworkPolicyIngressRule{{
			Ports: []networkingv1.NetworkPolicyPort{{
				Protocol: ptr(corev1.ProtocolTCP), Port: ptr(intstr.FromInt32(relayPort)),
			}},
		}},
	}
}

func (r *TenantReconciler) ensureRelayIngressPolicy(ctx context.Context, tenant *virtfoundryv1alpha1.Tenant, nsName string) error {
	np := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: relayIngressPolicyName, Namespace: nsName}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, np, func() error {
		np.Labels = isolationObjectLabels(tenant)
		np.Spec = relayIngressPolicySpec()
		return controllerutil.SetControllerReference(tenant, np, r.Scheme)
	})
	return err
}
