package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	virtfoundryv1alpha1 "github.com/virtfoundry/operator/api/v1alpha1"
)

func TestInstancePhaseFromVMRunning(t *testing.T) {
	vm := &kubevirtv1.VirtualMachine{}
	vm.Status.PrintableStatus = kubevirtv1.VirtualMachineStatusRunning
	if got := instancePhaseFromVM(vm); got != instancePhaseRunning {
		t.Fatalf("got %q", got)
	}
}

func TestPreferGuestIPPublicNic(t *testing.T) {
	ip := preferGuestIP([]kubevirtv1.VirtualMachineInstanceNetworkInterface{
		{Name: podNetworkName, IP: "10.233.1.5"},
		{Name: publicNetworkName, IP: "10.0.50.12"},
	})
	if ip != "10.0.50.12" {
		t.Fatalf("got %q", ip)
	}
}

func TestGuestNodeClearedWhenFinished(t *testing.T) {
	vmi := &kubevirtv1.VirtualMachineInstance{}
	vmi.Status.NodeName = "worker-01"
	vmi.Status.Phase = kubevirtv1.Running
	if got := guestNode(vmi); got != "worker-01" {
		t.Fatalf("running: got %q", got)
	}
	vmi.Status.Phase = kubevirtv1.Succeeded
	if got := guestNode(vmi); got != "" {
		t.Fatalf("finished: got %q", got)
	}
}

// The template was deleted after the VM started: the Instance fails, the guest runs on.
func TestReconcileFollowsGuestWhenSpecCannotBeBuilt(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	_ = virtfoundryv1alpha1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = kubevirtv1.AddToScheme(scheme)
	key := types.NamespacedName{Namespace: "virtfoundry-tenant-acme", Name: "vm-a"}
	meta := metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace}

	inst := &virtfoundryv1alpha1.Instance{
		ObjectMeta: *meta.DeepCopy(),
		Spec:       virtfoundryv1alpha1.InstanceSpec{TemplateRef: &virtfoundryv1alpha1.LocalObjectRef{Name: "gone"}},
		Status:     virtfoundryv1alpha1.InstanceStatus{NodeName: "old", IP: "10.0.0.77"},
	}
	inst.Finalizers = []string{instanceFinalizer}
	inst.Annotations = map[string]string{annotationAllowPodNetwork: "true"}
	vmi := &kubevirtv1.VirtualMachineInstance{ObjectMeta: meta}
	vmi.Status.Phase, vmi.Status.NodeName = kubevirtv1.Running, "new"
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: key.Namespace, Labels: map[string]string{labelPartOf: partOfVirtFoundry, labelTenant: "acme"}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(inst).WithObjects(ns, inst, vmi).Build()
	r := &InstanceReconciler{Client: c, Scheme: scheme}

	check := func(node string) {
		t.Helper()
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
		got := &virtfoundryv1alpha1.Instance{}
		if err := c.Get(ctx, key, got); err != nil {
			t.Fatal(err)
		}
		if got.Status.Phase != virtfoundryv1alpha1.PhaseFailed || got.Status.NodeName != node || got.Status.IP != "" {
			t.Fatalf("want Failed on %q without the old IP, got %+v", node, got.Status)
		}
	}
	check("new")
	if err := c.Delete(ctx, vmi); err != nil {
		t.Fatal(err)
	}
	check("")
}
