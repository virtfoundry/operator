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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// InstanceNicSpec defines a network interface on an Instance.
type InstanceNicSpec struct {
	// Name interface identifier within the instance.
	Name string `json:"name"`

	// NetworkRef names the Network CR to attach.
	NetworkRef LocalObjectRef `json:"networkRef"`
}

// InstanceSpec is the desired state of an Instance.
type InstanceSpec struct {
	// DisplayName shown in UI/REST.
	DisplayName string `json:"displayName"`

	// OfferingRef names the ServiceOffering CR.
	// +optional
	OfferingRef *LocalObjectRef `json:"offeringRef,omitempty"`

	// TemplateRef names the Template CR.
	// +optional
	TemplateRef *LocalObjectRef `json:"templateRef,omitempty"`

	// Nics network interfaces to attach.
	// +optional
	Nics []InstanceNicSpec `json:"nics,omitempty"`

	// SSHKeyRefs names SSHKey CRs injected at boot.
	// +optional
	SSHKeyRefs []LocalObjectRef `json:"sshKeyRefs,omitempty"`

	// CloudInitSecretRef points at a Secret holding cloud-init user-data
	// (default key: userData) in the Instance namespace. When set, it overrides
	// Template cloud-init (secret or legacy string); sshKeyRefs still merge on top.
	// +optional
	CloudInitSecretRef *SecretKeyRef `json:"cloudInitSecretRef,omitempty"`

	// CloudInitUserData is optional inline guest cloud-init user-data.
	// When non-empty and CloudInitSecretRef is unset, it overrides Template
	// cloud-init; sshKeyRefs still merge on top.
	// Prefer CloudInitSecretRef so passwords are not stored on the Instance CR.
	// +optional
	CloudInitUserData string `json:"cloudInitUserData,omitempty"`

	// DedicatedCPU requests host CPU pinning. Applied only when the referenced
	// Offering is platform-owned (label virtfoundry.io/platform-owned=true);
	// otherwise ignored (issue #23). Prefer Offering.spec.dedicatedCPU on
	// platform catalog Offerings.
	// +optional
	DedicatedCPU bool `json:"dedicatedCPU,omitempty"`

	// PowerState is Running or Halted (maps to KubeVirt RunStrategy).
	// +kubebuilder:validation:Enum=Running;Halted
	// +optional
	PowerState string `json:"powerState,omitempty"`

	// Tags are free-form user labels persisted on the Instance and returned
	// unchanged by the REST API and UI.
	// +optional
	Tags []string `json:"tags,omitempty"`

	// Import optional CloudStack/other import identity.
	// +optional
	Import *ImportMeta `json:"import,omitempty"`
}

// InstanceStatus is the observed state of an Instance.
type InstanceStatus struct {
	// Phase is Pending|Ready|Failed|Terminating.
	// +optional
	Phase string `json:"phase,omitempty"`

	// KubeVirtName is the reconciled VirtualMachine name.
	// +optional
	KubeVirtName string `json:"kubevirtName,omitempty"`

	// IP primary guest IP address.
	// +optional
	IP string `json:"ip,omitempty"`

	// NodeName is the node running the guest, empty while it has none.
	// +optional
	NodeName string `json:"nodeName,omitempty"`

	// ErrorMessage last reconcile error message.
	// +optional
	ErrorMessage string `json:"errorMessage,omitempty"`

	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=vf-instance
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="IP",type=string,JSONPath=`.status.ip`
// +kubebuilder:printcolumn:name="Node",type=string,JSONPath=`.status.nodeName`,priority=1
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// Instance is the Schema for the instances API.
type Instance struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   InstanceSpec   `json:"spec,omitempty"`
	Status InstanceStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// InstanceList contains a list of Instance.
type InstanceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Instance `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Instance{}, &InstanceList{})
}
