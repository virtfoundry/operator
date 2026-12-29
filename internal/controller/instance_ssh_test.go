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
	"encoding/json"
	"errors"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	virtfoundryv1alpha1 "github.com/virtfoundry/operator/api/v1alpha1"
)

const (
	sshVM    = "web"
	sshSvc   = "web-ssh"
	sshNet   = "net-a"
	sshVMIP  = "10.9.0.5"
	sshPodIP = "10.233.1.7"
	sshNode  = "worker-1"
)

type sshLab struct {
	t    *testing.T
	c    client.Client
	r    *InstanceReconciler
	inst *virtfoundryv1alpha1.Instance
}

func sshService(owner types.UID) *corev1.Service {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: sshSvc, Namespace: testTenantNS, UID: "svc-1", Labels: map[string]string{labelVMSSH: sshVM}},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort, Ports: []corev1.ServicePort{{Name: sshPortName, Port: 22, NodePort: 30022}}},
	}
	if owner != "" {
		svc.OwnerReferences = []metav1.OwnerReference{{
			APIVersion: virtfoundryv1alpha1.GroupVersion.String(), Kind: "Instance", Name: sshVM, UID: owner,
		}}
	}
	return svc
}

func newSSHLab(t *testing.T, objs ...client.Object) *sshLab {
	t.Helper()
	scheme := lbTestScheme(t)
	if err := kubevirtv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	inst := &virtfoundryv1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: sshVM, Namespace: testTenantNS, UID: "vm-1"}}
	net := &virtfoundryv1alpha1.Network{
		ObjectMeta: metav1.ObjectMeta{Name: sshNet, Namespace: testTenantNS, UID: "net-1"},
		Spec:       virtfoundryv1alpha1.NetworkSpec{NetworkType: networkTypeIsolated, CIDR: "10.9.0.0/24"},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(objs, inst, net)...).
		WithStatusSubresource(&virtfoundryv1alpha1.Instance{}).Build()
	return &sshLab{t: t, c: c, inst: inst, r: &InstanceReconciler{Client: c, Scheme: scheme, RelayImage: "example/operator@sha256:1"}}
}

func sshVMI(node, ip string) *kubevirtv1.VirtualMachineInstance {
	return &kubevirtv1.VirtualMachineInstance{
		Spec: kubevirtv1.VirtualMachineInstanceSpec{
			Tolerations: []corev1.Toleration{{Key: "vms", Operator: corev1.TolerationOpExists}},
			Networks: []kubevirtv1.Network{{
				Name: testNICEth0, NetworkSource: kubevirtv1.NetworkSource{Multus: &kubevirtv1.MultusNetwork{NetworkName: sshNet}},
			}},
		},
		Status: kubevirtv1.VirtualMachineInstanceStatus{
			NodeName:   node,
			Interfaces: []kubevirtv1.VirtualMachineInstanceNetworkInterface{{Name: testNICEth0, IP: ip}},
		},
	}
}

func (l *sshLab) sync(vmi *kubevirtv1.VirtualMachineInstance) {
	l.t.Helper()
	ip := preferGuestIP(vmi.Status.Interfaces)
	if err := l.r.syncSSH(context.Background(), l.inst, vmi, ip); err != nil {
		l.t.Fatal(err)
	}
}

func (l *sshLab) relays() []corev1.Pod {
	l.t.Helper()
	list := &corev1.PodList{}
	if err := l.c.List(context.Background(), list, client.InNamespace(testTenantNS)); err != nil {
		l.t.Fatal(err)
	}
	return list.Items
}

func (l *sshLab) relay() *corev1.Pod {
	l.t.Helper()
	pods := l.relays()
	if len(pods) != 1 {
		l.t.Fatalf("relays = %d, want 1", len(pods))
	}
	return &pods[0]
}

func (l *sshLab) setPod(phase corev1.PodPhase, ready bool) {
	l.t.Helper()
	p := l.relay()
	p.Status = corev1.PodStatus{Phase: phase, PodIP: sshPodIP}
	if ready {
		p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	}
	if err := l.c.Status().Update(context.Background(), p); err != nil {
		l.t.Fatal(err)
	}
}

// target is where the SSH NodePort sends traffic: "ip:port", or "" for nowhere.
func (l *sshLab) target() string {
	l.t.Helper()
	list := &discoveryv1.EndpointSliceList{}
	if err := l.c.List(context.Background(), list, client.MatchingLabels{discoveryv1.LabelServiceName: sshSvc}); err != nil {
		l.t.Fatal(err)
	}
	if len(list.Items) != 1 {
		l.t.Fatalf("slices = %d, want 1", len(list.Items))
	}
	s := list.Items[0]
	if len(s.OwnerReferences) != 1 || s.OwnerReferences[0].Kind != "Service" {
		l.t.Fatalf("slice must go with the Service: %+v", s.OwnerReferences)
	}
	if len(s.Endpoints) == 0 {
		return ""
	}
	if *s.Ports[0].Name != sshPortName {
		l.t.Fatalf("slice port must match the Service port by name: %+v", s.Ports)
	}
	return s.Endpoints[0].Addresses[0] + ":" + strings.TrimSpace(string(mustJSON(l.t, s.Ports[0].Port)))
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (l *sshLab) wantCondition(status metav1.ConditionStatus, reason string) {
	l.t.Helper()
	c := meta.FindStatusCondition(l.inst.Status.Conditions, conditionSSHReachable)
	if c == nil || c.Status != status || c.Reason != reason {
		l.t.Fatalf("condition = %+v, want %s %s", c, status, reason)
	}
}

func TestSSHRelayFollowsVM(t *testing.T) {
	l := newSSHLab(t, sshService("vm-1"))
	vmi := sshVMI(sshNode, sshVMIP)

	l.sync(vmi)
	if got := l.target(); got != "" {
		t.Fatalf("relay not ready yet, target = %q", got)
	}
	l.wantCondition(metav1.ConditionFalse, "RelayPending")
	first := l.relay().Name

	l.setPod(corev1.PodRunning, true)
	l.sync(vmi)
	if got := l.target(); got != sshPodIP+":2222" {
		t.Fatalf("target = %q", got)
	}
	l.wantCondition(metav1.ConditionTrue, "RelayReady")
	if l.relay().Name != first {
		t.Fatal("a healthy relay was recreated")
	}

	// Stopped: the old IP can go to another VM.
	l.sync(&kubevirtv1.VirtualMachineInstance{})
	if got := l.target(); got != "" || len(l.relays()) != 0 {
		t.Fatalf("stopped VM: target = %q, relays = %d", got, len(l.relays()))
	}
	l.wantCondition(metav1.ConditionFalse, "NoIP")

	for _, moved := range []*kubevirtv1.VirtualMachineInstance{sshVMI("worker-2", sshVMIP), sshVMI("worker-2", "10.9.0.6")} {
		before := ""
		if pods := l.relays(); len(pods) == 1 {
			before = pods[0].Name
		}
		l.sync(moved)
		if l.relay().Name == before {
			t.Fatal("relay not replaced after the VM moved")
		}
		if got := l.target(); got != "" {
			t.Fatalf("target = %q before the new relay is ready", got)
		}
	}

	// SSH no longer exposed. Garbage collection does not cover the pod.
	if err := l.c.Delete(context.Background(), sshService("vm-1")); err != nil {
		t.Fatal(err)
	}
	l.sync(sshVMI("worker-2", "10.9.0.6"))
	if n := len(l.relays()); n != 0 {
		t.Fatalf("relays left behind: %d", n)
	}
	if c := meta.FindStatusCondition(l.inst.Status.Conditions, conditionSSHReachable); c != nil {
		t.Fatalf("condition left behind: %+v", c)
	}
}

func TestSSHRelayReplacesFailedPod(t *testing.T) {
	l := newSSHLab(t, sshService("vm-1"))
	vmi := sshVMI(sshNode, sshVMIP)
	l.sync(vmi)
	l.setPod(corev1.PodFailed, false) // evicted by its node
	l.sync(vmi)
	l.sync(vmi)
	if p := l.relay(); p.Status.Phase == corev1.PodFailed {
		t.Fatal("failed relay kept")
	}
}

// A VM must not inherit the exposure of an earlier VM with its name.
func TestSSHRelayIgnoresServicesOfOthers(t *testing.T) {
	for name, owner := range map[string]types.UID{"earlier VM": "vm-0", "no owner": ""} {
		t.Run(name, func(t *testing.T) {
			l := newSSHLab(t, sshService(owner))
			l.sync(sshVMI(sshNode, sshVMIP))
			slices := &discoveryv1.EndpointSliceList{}
			if err := l.c.List(context.Background(), slices); err != nil {
				t.Fatal(err)
			}
			if len(l.relays()) != 0 || len(slices.Items) != 0 {
				t.Fatalf("relays = %d, slices = %d", len(l.relays()), len(slices.Items))
			}
		})
	}
}

func TestSSHWithoutRelayGoesToTheVM(t *testing.T) {
	public := sshVMI(sshNode, "203.0.113.9")
	public.Spec.Networks[0].Multus.NetworkName = operatorNamespace + "/" + sshNet
	pod := sshVMI(sshNode, "10.233.4.4")
	pod.Spec.Networks[0].NetworkSource = kubevirtv1.NetworkSource{Pod: &kubevirtv1.PodNetwork{}}
	for name, tc := range map[string]struct {
		vmi   *kubevirtv1.VirtualMachineInstance
		image string
		want  string
	}{
		"network of another namespace": {public, "img", "203.0.113.9:22"},
		"pod network":                  {pod, "img", "10.233.4.4:22"},
		"no relay image":               {sshVMI(sshNode, sshVMIP), "", sshVMIP + ":22"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newSSHLab(t, sshService("vm-1"))
			l.r.RelayImage = tc.image
			l.sync(tc.vmi)
			if got := l.target(); got != tc.want || len(l.relays()) != 0 {
				t.Fatalf("target = %q, relays = %d", got, len(l.relays()))
			}
			l.wantCondition(metav1.ConditionTrue, "Direct")
		})
	}
}

func TestSSHRelayPodIsPinnedAndUnprivileged(t *testing.T) {
	l := newSSHLab(t, sshService("vm-1"))
	l.sync(sshVMI(sshNode, sshVMIP))
	p := l.relay()
	if !metav1.IsControlledBy(p, l.inst) || p.Labels[labelSSHRelay] == "" {
		t.Fatalf("metadata = %+v", p.ObjectMeta)
	}
	if got := p.Annotations["k8s.v1.cni.cncf.io/networks"]; got != sshNet+"-relay" {
		t.Fatalf("networks = %q", got)
	}
	field := p.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms[0].MatchFields[0]
	if field.Key != "metadata.name" || field.Values[0] != sshNode {
		t.Fatalf("node = %+v", field)
	}
	if len(p.Spec.Tolerations) != 1 || p.Spec.Tolerations[0].Key != "vms" {
		t.Fatalf("a relay needs the tolerations of its VM: %+v", p.Spec.Tolerations)
	}
	ctr := p.Spec.Containers[0]
	if strings.Join(ctr.Command, " ") != "/manager relay 2222="+sshVMIP+":22" {
		t.Fatalf("command = %q", ctr.Command)
	}
	sc := ctr.SecurityContext
	if *p.Spec.AutomountServiceAccountToken || !*p.Spec.SecurityContext.RunAsNonRoot ||
		*sc.AllowPrivilegeEscalation || !*sc.ReadOnlyRootFilesystem || sc.Capabilities.Drop[0] != "ALL" {
		t.Fatalf("relay is not locked down: %+v %+v", p.Spec.SecurityContext, sc)
	}
	// Without explicit values the tenant LimitRange charges 1 CPU and 1Gi.
	if ctr.Resources.Limits.Cpu().IsZero() || ctr.Resources.Limits.Memory().IsZero() || ctr.Resources.Requests.Cpu().IsZero() {
		t.Fatalf("resources = %+v", ctr.Resources)
	}
}

func getRelayNAD(t *testing.T, c client.Client) *unstructured.Unstructured {
	t.Helper()
	nad := &unstructured.Unstructured{}
	nad.SetGroupVersionKind(nadGVK)
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: testTenantNS, Name: sshNet + "-relay"}, nad); err != nil {
		t.Fatal(err)
	}
	return nad
}

// The relay sits on the tenant bridge and shares the address pool of the VMs, but
// it must neither take its default route from there nor route for the tenant.
func TestSSHRelayNAD(t *testing.T) {
	l := newSSHLab(t, sshService("vm-1"))
	l.sync(sshVMI(sshNode, sshVMIP))
	nad := getRelayNAD(t, l.c)
	if o := nad.GetOwnerReferences(); len(o) != 1 || o[0].Kind != "Network" || o[0].Name != sshNet {
		t.Fatalf("owner = %+v", o)
	}
	raw, _, _ := unstructured.NestedString(nad.Object, "spec", "config")
	var relay struct {
		Name    string           `json:"name"`
		Plugins []map[string]any `json:"plugins"`
	}
	if err := json.Unmarshal([]byte(raw), &relay); err != nil {
		t.Fatal(err)
	}
	vmRaw, err := buildIsolatedNADConfig(testTenantNS+"-"+sshNet, bridgeForNamespace(testTenantNS), "10.9.0.0/24")
	if err != nil {
		t.Fatal(err)
	}
	var vm map[string]any
	if err := json.Unmarshal([]byte(vmRaw), &vm); err != nil {
		t.Fatal(err)
	}
	bridge := relay.Plugins[0]
	ipam := bridge["ipam"].(map[string]any)
	if relay.Name != vm["name"] || bridge["bridge"] != vm["bridge"] || ipam["subnet"] != vm["ipam"].(map[string]any)["subnet"] {
		t.Fatalf("not on the VM network: %s", raw)
	}
	if ipam["routes"] != nil || bridge["isGateway"] != false || bridge["ipMasq"] != false {
		t.Fatalf("relay would answer clients through the tenant network: %s", raw)
	}
	tuning := relay.Plugins[1]
	if tuning["type"] != "tuning" || tuning["sysctl"].(map[string]any)["net.ipv4.ip_forward"] != "0" {
		t.Fatalf("relay would route for the tenant: %s", raw)
	}
}

// "net-a-relay" can also be the name of a tenant network.
func TestSSHRelayRefusesNADOfAnotherNetwork(t *testing.T) {
	other := newNADObject(&virtfoundryv1alpha1.Network{ObjectMeta: metav1.ObjectMeta{Name: sshNet + "-relay", Namespace: testTenantNS}}, "{}")
	l := newSSHLab(t, sshService("vm-1"), other)
	vmi := sshVMI(sshNode, sshVMIP)
	if err := l.r.syncSSH(context.Background(), l.inst, vmi, sshVMIP); err == nil {
		t.Fatal("expected an error")
	}
	l.wantCondition(metav1.ConditionFalse, "RelayFailed")
	if raw, _, _ := unstructured.NestedString(getRelayNAD(t, l.c).Object, "spec", "config"); raw != "{}" || len(l.relays()) != 0 {
		t.Fatalf("config = %s, relays = %d", raw, len(l.relays()))
	}
}

func TestSSHConditionSaysWhyTheRelayDoesNotStart(t *testing.T) {
	l := newSSHLab(t, sshService("vm-1"))
	vmi := sshVMI(sshNode, sshVMIP)
	l.sync(vmi)
	p := l.relay()
	p.Status.ContainerStatuses = []corev1.ContainerStatus{{State: corev1.ContainerState{
		Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "no such image"},
	}}}
	if err := l.c.Status().Update(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	l.sync(vmi)
	l.wantCondition(metav1.ConditionFalse, "RelayPending")
	if msg := meta.FindStatusCondition(l.inst.Status.Conditions, conditionSSHReachable).Message; !strings.Contains(msg, "ImagePullBackOff") {
		t.Fatalf("message = %q", msg)
	}
}

func TestRelayIngressPolicyOpensOnlyRelays(t *testing.T) {
	spec := relayIngressPolicySpec()
	if _, ok := spec.PodSelector.MatchLabels[labelSSHRelay]; !ok {
		t.Fatalf("policy must select relays only: %+v", spec.PodSelector)
	}
	// Traffic from another node arrives with a node address, which Cilium matches
	// with no ipBlock: only a rule without peers accepts it.
	if len(spec.Ingress) != 1 || spec.Ingress[0].From != nil || spec.Ingress[0].Ports[0].Port.IntValue() != relayPort {
		t.Fatalf("ingress = %+v", spec.Ingress)
	}
	if len(spec.PolicyTypes) != 1 || spec.PolicyTypes[0] != "Ingress" {
		t.Fatalf("types = %+v", spec.PolicyTypes)
	}
}

// The address of a lost relay can go to a pod of another tenant.
func TestSSHPointsNowhereWhenTheRelayCannotBeKept(t *testing.T) {
	l := newSSHLab(t, sshService("vm-1"))
	vmi := sshVMI(sshNode, sshVMIP)
	l.sync(vmi)
	l.setPod(corev1.PodRunning, true)
	l.sync(vmi)
	if l.target() == "" {
		t.Fatal("relay not in use")
	}
	l.setPod(corev1.PodFailed, false)
	l.r.Client = interceptor.NewClient(l.c.(client.WithWatch), interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, o client.Object, opts ...client.CreateOption) error {
			if _, ok := o.(*corev1.Pod); ok {
				return errors.New("exceeded quota")
			}
			return c.Create(ctx, o, opts...)
		},
	})
	if err := l.r.syncSSH(context.Background(), l.inst, vmi, sshVMIP); err == nil {
		t.Fatal("expected an error")
	}
	if got := l.target(); got != "" {
		t.Fatalf("target = %q", got)
	}
	l.wantCondition(metav1.ConditionFalse, "RelayFailed")
}

// The VM keeps running when its Instance can no longer be reconciled, for example
// because its template was deleted, and SSH can be exposed meanwhile.
func TestSSHSyncedWhileInstanceFails(t *testing.T) {
	vmi := sshVMI(sshNode, sshVMIP)
	vmi.ObjectMeta = metav1.ObjectMeta{Name: sshVM, Namespace: testTenantNS}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: testTenantNS, Labels: map[string]string{
		labelTenant: "x", labelManagedBy: managedByOperator, labelPartOf: partOfVirtFoundry,
	}}}
	l := newSSHLab(t, sshService("vm-1"), vmi, ns)
	l.inst.Finalizers = []string{instanceFinalizer}
	if err := l.c.Update(context.Background(), l.inst); err != nil {
		t.Fatal(err)
	}
	if _, err := l.r.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(l.inst)}); err != nil {
		t.Fatal(err)
	}
	if err := l.c.Get(context.Background(), client.ObjectKeyFromObject(l.inst), l.inst); err != nil {
		t.Fatal(err)
	}
	if l.inst.Status.Phase != virtfoundryv1alpha1.PhaseFailed {
		t.Fatalf("status = %+v", l.inst.Status)
	}
	l.relay()
	l.wantCondition(metav1.ConditionFalse, "RelayPending")
}
