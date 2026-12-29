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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	virtfoundryv1alpha1 "github.com/virtfoundry/operator/api/v1alpha1"
)

// schemalessCRD stands in for a CRD of KubeVirt or Multus.
func schemalessCRD(group, version, kind, plural string) *apiextensionsv1.CustomResourceDefinition {
	return &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: plural + "." + group},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Group: group,
			Names: apiextensionsv1.CustomResourceDefinitionNames{Kind: kind, ListKind: kind + "List", Plural: plural},
			Scope: apiextensionsv1.NamespaceScoped,
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{{
				Name: version, Served: true, Storage: true,
				Schema: &apiextensionsv1.CustomResourceValidation{OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
					Type: "object", XPreserveUnknownFields: ptr(true),
				}},
			}},
		},
	}
}

// The unit tests cover the decisions. This one runs the controller against a real
// API server: watches, field validation and quota.
var _ = Describe("SSH relay", func() {
	const ns = "virtfoundry-tenant-ssh-vm"
	key := client.ObjectKey{Namespace: ns, Name: sshVM}

	It("exposes a VM on a tenant network through a relay", func() {
		Expect(kubevirtv1.AddToScheme(scheme.Scheme)).To(Succeed())
		_, err := envtest.InstallCRDs(cfg, envtest.CRDInstallOptions{CRDs: []*apiextensionsv1.CustomResourceDefinition{
			schemalessCRD("kubevirt.io", "v1", "VirtualMachine", "virtualmachines"),
			schemalessCRD("kubevirt.io", "v1", "VirtualMachineInstance", "virtualmachineinstances"),
			schemalessCRD(nadGVK.Group, nadGVK.Version, nadKind, "network-attachment-definitions"),
		}})
		Expect(err).NotTo(HaveOccurred())

		mgr, err := ctrl.NewManager(cfg, ctrl.Options{Scheme: scheme.Scheme, Metrics: metricsserver.Options{BindAddress: "0"}})
		Expect(err).NotTo(HaveOccurred())
		Expect((&InstanceReconciler{Client: mgr.GetClient(), Scheme: mgr.GetScheme(), RelayImage: "example/operator:1"}).SetupWithManager(mgr)).To(Succeed())
		go func() {
			defer GinkgoRecover()
			Expect(mgr.Start(ctx)).To(Succeed())
		}()

		meta1 := metav1.ObjectMeta{Name: sshVM, Namespace: ns}
		create := func(o client.Object) { GinkgoHelper(); Expect(k8sClient.Create(ctx, o)).To(Succeed()) }
		create(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: map[string]string{labelTenant: "ssh-vm", labelManagedBy: managedByOperator, labelPartOf: partOfVirtFoundry}}})
		network := &virtfoundryv1alpha1.Network{
			ObjectMeta: metav1.ObjectMeta{Name: sshNet, Namespace: ns},
			Spec:       virtfoundryv1alpha1.NetworkSpec{Name: sshNet, NetworkType: networkTypeIsolated, CIDR: "10.9.0.0/24"},
		}
		create(network)
		network.Status.NADName, network.Status.NADNamespace = sshNet, ns
		Expect(k8sClient.Status().Update(ctx, network)).To(Succeed())
		create(&virtfoundryv1alpha1.Template{
			ObjectMeta: metav1.ObjectMeta{Name: testTemplateName, Namespace: ns},
			Spec: virtfoundryv1alpha1.TemplateSpec{
				DisplayName: testTemplateName, Image: catalogUbuntuImage, SourceType: sourceTypeContainer, OSType: osTypeLinux,
			},
		})
		create(&virtfoundryv1alpha1.Offering{
			ObjectMeta: metav1.ObjectMeta{Name: testOfferingSmall, Namespace: ns},
			Spec:       virtfoundryv1alpha1.OfferingSpec{DisplayName: testOfferingSmall, CPU: 1, MemoryMi: 256},
		})
		// The quota controller does not run here: its status is what admission reads.
		quota := &corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Name: "full", Namespace: ns}, Spec: corev1.ResourceQuotaSpec{
			Hard: corev1.ResourceList{corev1.ResourcePods: resource.MustParse("0")},
		}}
		create(quota)
		quota.Status = corev1.ResourceQuotaStatus{Hard: quota.Spec.Hard, Used: quota.Spec.Hard}
		Expect(k8sClient.Status().Update(ctx, quota)).To(Succeed())

		vmi := sshVMI(sshNode, sshVMIP)
		vmi.ObjectMeta = meta1
		vmi.Status.Phase = kubevirtv1.Running
		create(vmi)
		inst := &virtfoundryv1alpha1.Instance{ObjectMeta: meta1, Spec: virtfoundryv1alpha1.InstanceSpec{
			DisplayName: sshVM, OfferingRef: &virtfoundryv1alpha1.LocalObjectRef{Name: testOfferingSmall},
			TemplateRef: &virtfoundryv1alpha1.LocalObjectRef{Name: testTemplateName},
			Nics:        []virtfoundryv1alpha1.InstanceNicSpec{{Name: testNICEth0, NetworkRef: virtfoundryv1alpha1.LocalObjectRef{Name: sshNet}}},
		}}
		create(inst)

		condition := func() string {
			got := &virtfoundryv1alpha1.Instance{}
			if err := k8sClient.Get(ctx, key, got); err != nil {
				return err.Error()
			}
			c := meta.FindStatusCondition(got.Status.Conditions, conditionSSHReachable)
			if c == nil {
				return "phase " + got.Status.Phase + " " + got.Status.ErrorMessage
			}
			return c.Reason + ": " + c.Message
		}
		relays := func() []corev1.Pod {
			list := &corev1.PodList{}
			Expect(k8sClient.List(ctx, list, client.InNamespace(ns), client.HasLabels{labelSSHRelay})).To(Succeed())
			return list.Items
		}
		Eventually(condition, 10*time.Second).Should(HavePrefix("phase Running"))

		svc := &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: sshSvc, Namespace: ns, Labels: map[string]string{labelVMSSH: sshVM}, OwnerReferences: []metav1.OwnerReference{{
				APIVersion: virtfoundryv1alpha1.GroupVersion.String(), Kind: "Instance", Name: sshVM, UID: inst.UID,
			}}},
			Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort, Ports: []corev1.ServicePort{{Name: sshPortName, Port: sshPort}}},
		}
		create(svc)
		By("saying why the relay cannot be created")
		Eventually(condition, 10*time.Second).Should(And(HavePrefix("RelayFailed"), ContainSubstring("exceeded quota")))

		By("creating it once there is room")
		Expect(k8sClient.Delete(ctx, quota)).To(Succeed())
		Eventually(func() error { // any change of the Instance; otherwise it waits for the 30s requeue
			return k8sClient.Patch(ctx, inst, client.RawPatch("application/merge-patch+json", []byte(`{"metadata":{"annotations":{"test":"`+time.Now().String()+`"}}}`)))
		}).Should(Succeed())
		Eventually(relays, 15*time.Second).Should(HaveLen(1))

		By("sending the Service to it when it is ready")
		pod := relays()[0]
		pod.Status = corev1.PodStatus{Phase: corev1.PodRunning, PodIP: sshPodIP, PodIPs: []corev1.PodIP{{IP: sshPodIP}}, Conditions: []corev1.PodCondition{{
			Type: corev1.PodReady, Status: corev1.ConditionTrue,
		}}}
		Expect(k8sClient.Status().Update(ctx, &pod)).To(Succeed())
		Eventually(func(g Gomega) {
			slice := &discoveryv1.EndpointSlice{}
			g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(svc), slice)).To(Succeed())
			g.Expect(slice.Endpoints).To(HaveLen(1))
			g.Expect(slice.Endpoints[0].Addresses).To(Equal([]string{sshPodIP}))
			g.Expect(*slice.Ports[0].Port).To(BeEquivalentTo(relayPort))
		}, 10*time.Second).Should(Succeed())
		Eventually(condition, 10*time.Second).Should(HavePrefix("RelayReady"))

		By("removing it with the exposure")
		Expect(k8sClient.Delete(ctx, svc)).To(Succeed())
		Eventually(relays, 10*time.Second).Should(BeEmpty())
		Eventually(condition, 10*time.Second).Should(HavePrefix("phase Running"))
	})
})
