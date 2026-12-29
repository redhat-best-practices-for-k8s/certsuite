// Copyright (C) 2020-2026 Red Hat, Inc.
//
// This program is free software; you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation; either version 2 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU General Public License for more details.
//
// You should have received a copy of the GNU General Public License along
// with this program; if not, write to the Free Software Foundation, Inc.,
// 51 Franklin Street, Fifth Floor, Boston, MA 02110-1301 USA.

package platform

import (
	"testing"

	"github.com/redhat-best-practices-for-k8s/certsuite/pkg/checksdb"
	"github.com/redhat-best-practices-for-k8s/certsuite/pkg/provider"
	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestServiceMeshRecognizesIstioNativeSidecar(t *testing.T) {
	restartAlways := corev1.ContainerRestartPolicyAlways
	meshed := provider.NewPod(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "test-0", Namespace: "test-cnf"},
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{
				{Name: "istio-validation", Image: "proxyv2:1.31.4-am1"},
				{Name: provider.IstioProxyContainerName, Image: "proxyv2:1.31.4-am1", RestartPolicy: &restartAlways},
			},
			Containers: []corev1.Container{{Name: "test", Image: "workload:latest"}},
		},
		Status: corev1.PodStatus{
			InitContainerStatuses: []corev1.ContainerStatus{{
				Name:  provider.IstioProxyContainerName,
				Ready: true,
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			}},
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "test",
				Ready: true,
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			}},
		},
	})
	unmeshed := provider.NewPod(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "test-1", Namespace: "test-cnf"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "test", Image: "workload:latest"}}},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "test",
				Ready: true,
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			}},
		},
	})

	passed := checksdb.NewCheck("platform-alteration-service-mesh-usage", nil)
	testServiceMesh(passed, &provider.TestEnvironment{Pods: []*provider.Pod{&meshed}})
	assert.Equal(t, checksdb.CheckResult(checksdb.CheckResultPassed), passed.Result)

	failed := checksdb.NewCheck("platform-alteration-service-mesh-usage", nil)
	testServiceMesh(failed, &provider.TestEnvironment{Pods: []*provider.Pod{&unmeshed}})
	assert.Equal(t, checksdb.CheckResult(checksdb.CheckResultFailed), failed.Result)
	assert.Contains(t, failed.GetLogs(), "found without service mesh")
}
