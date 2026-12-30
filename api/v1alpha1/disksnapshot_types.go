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

// DiskSnapshotSpec is the desired state of a DiskSnapshot.
type DiskSnapshotSpec struct {
	// Name display label shown in UI/REST.
	Name string `json:"name"`

	// DiskRef names the source Disk CR.
	DiskRef LocalObjectRef `json:"diskRef"`

	// Tags are free-form user labels persisted on the DiskSnapshot and returned
	// unchanged by the REST API and UI.
	// +optional
	Tags []string `json:"tags,omitempty"`
}

// DiskSnapshotStatus is the observed state of a DiskSnapshot.
type DiskSnapshotStatus struct {
	// Phase is Pending|Ready|Failed|Terminating.
	// +optional
	Phase string `json:"phase,omitempty"`

	// VolumeSnapshotName is the reconciled VolumeSnapshot name.
	// +optional
	VolumeSnapshotName string `json:"volumeSnapshotName,omitempty"`

	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=vf-disksnap

// DiskSnapshot is the Schema for the disksnapshots API.
type DiskSnapshot struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   DiskSnapshotSpec   `json:"spec,omitempty"`
	Status DiskSnapshotStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// DiskSnapshotList contains a list of DiskSnapshot.
type DiskSnapshotList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []DiskSnapshot `json:"items"`
}

func init() {
	SchemeBuilder.Register(&DiskSnapshot{}, &DiskSnapshotList{})
}
