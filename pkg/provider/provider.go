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

package provider

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"time"

	"fmt"
	"strings"

	"encoding/json"

	nadClient "github.com/k8snetworkplumbingwg/network-attachment-definition-client/pkg/apis/k8s.cni.cncf.io/v1"
	configv1 "github.com/openshift/api/config/v1"
	mcv1 "github.com/openshift/api/machineconfiguration/v1"
	olmv1 "github.com/operator-framework/api/pkg/operators/v1"
	olmv1Alpha "github.com/operator-framework/api/pkg/operators/v1alpha1"
	olmpkgv1 "github.com/operator-framework/operator-lifecycle-manager/pkg/package-server/apis/operators/v1"
	"github.com/redhat-best-practices-for-k8s/certsuite/internal/clientsholder"
	"github.com/redhat-best-practices-for-k8s/certsuite/internal/log"
	"github.com/redhat-best-practices-for-k8s/certsuite/pkg/autodiscover"
	"github.com/redhat-best-practices-for-k8s/certsuite/pkg/configuration"
	k8sPrivilegedDs "github.com/redhat-best-practices-for-k8s/privileged-daemonset"
	plibRuntime "github.com/redhat-openshift-ecosystem/openshift-preflight/certification"
	release "helm.sh/helm/v4/pkg/release/v1"
	scalingv1 "k8s.io/api/autoscaling/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// CentOS Stream CoreOS starts being used instead of rhcos from OCP 4.13 latest.
const (
	AffinityRequiredKey              = "AffinityRequired"
	containerName                    = "container-00"
	DaemonSetName                    = "certsuite-probe"
	probePodsTimeout                 = 5 * time.Minute
	CniNetworksStatusKey             = "k8s.v1.cni.cncf.io/network-status"
	skipConnectivityTestsLabel       = "redhat-best-practices-for-k8s.com/skip_connectivity_tests"
	skipMultusConnectivityTestsLabel = "redhat-best-practices-for-k8s.com/skip_multus_connectivity_tests"
	rhcosName                        = "Red Hat Enterprise Linux CoreOS"
	cscosName                        = "CentOS Stream CoreOS"
	rhelName                         = "Red Hat Enterprise Linux"
	// ZoneTopologyKey is the standard Kubernetes label for zone topology
	ZoneTopologyKey = "topology.kubernetes.io/zone"
)

const (
	// WorkerRoleLabel is the standard Kubernetes label for worker nodes.
	WorkerRoleLabel = "node-role.kubernetes.io/worker"
	// ControlPlaneRoleLabel is the standard Kubernetes label for control-plane nodes.
	ControlPlaneRoleLabel = "node-role.kubernetes.io/control-plane"
	// MasterRoleLabel is the deprecated Kubernetes label for master nodes (deprecated since k8s 1.20).
	MasterRoleLabel = "node-role.kubernetes.io/master"
)

// Node's roles labels. Node is role R if it has **any** of the labels of each list.
// Master's role label "master" is deprecated since k8s 1.20.
var (
	WorkerLabels = []string{WorkerRoleLabel}
	MasterLabels = []string{MasterRoleLabel, ControlPlaneRoleLabel}
)

type TestEnvironment struct { // rename this with testTarget
	Namespaces     []string `json:"testNamespaces"`
	AbnormalEvents []*Event

	// Pod Groupings
	Pods            []*Pod                 `json:"testPods"`
	ProbePods       map[string]*corev1.Pod // map from nodename to probePod
	AllPods         []*Pod                 `json:"AllPods"`
	CSVToPodListMap map[string][]*Pod      `json:"CSVToPodListMap"`
	PodStates       autodiscover.PodStates `json:"podStates"`

	// Deployment Groupings
	Deployments []*Deployment `json:"testDeployments"`
	// StatefulSet Groupings
	StatefulSets []*StatefulSet `json:"testStatefulSets"`

	// Note: Containers is a filtered list of objects based on a block list of disallowed container names.
	Containers             []*Container `json:"testContainers"`
	Operators              []*Operator  `json:"testOperators"`
	AllOperators           []*Operator  `json:"AllOperators"`
	AllOperatorsSummary    []string     `json:"AllOperatorsSummary"`
	AllCsvs                []*olmv1Alpha.ClusterServiceVersion
	PersistentVolumes      []corev1.PersistentVolume
	PersistentVolumeClaims []corev1.PersistentVolumeClaim
	ClusterRoleBindings    []rbacv1.ClusterRoleBinding
	RoleBindings           []rbacv1.RoleBinding
	Roles                  []rbacv1.Role

	Config  configuration.TestConfiguration
	params  configuration.TestParameters
	Crds    []*apiextv1.CustomResourceDefinition `json:"testCrds"`
	AllCrds []*apiextv1.CustomResourceDefinition

	HorizontalScaler             []*scalingv1.HorizontalPodAutoscaler `json:"testHorizontalScaler"`
	Services                     []*corev1.Service                    `json:"testServices"`
	AllServices                  []*corev1.Service                    `json:"testAllServices"`
	ServiceAccounts              []*corev1.ServiceAccount             `json:"testServiceAccounts"`
	AllServiceAccounts           []*corev1.ServiceAccount             `json:"AllServiceAccounts"`
	AllServiceAccountsMap        map[string]*corev1.ServiceAccount
	Nodes                        map[string]Node    `json:"-"`
	K8sVersion                   string             `json:"-"`
	OpenshiftVersion             string             `json:"-"`
	OCPStatus                    string             `json:"-"`
	HelmChartReleases            []*release.Release `json:"testHelmChartReleases"`
	ResourceQuotas               []corev1.ResourceQuota
	PodDisruptionBudgets         []policyv1.PodDisruptionBudget
	NetworkPolicies              []networkingv1.NetworkPolicy
	AllInstallPlans              []*olmv1Alpha.InstallPlan   `json:"AllInstallPlans"`
	AllSubscriptions             []olmv1Alpha.Subscription   `json:"AllSubscriptions"`
	AllCatalogSources            []*olmv1Alpha.CatalogSource `json:"AllCatalogSources"`
	AllPackageManifests          []*olmpkgv1.PackageManifest `json:"AllPackageManifests"`
	OperatorGroups               []*olmv1.OperatorGroup      `json:"OperatorGroups"`
	SriovNetworks                []unstructured.Unstructured
	AllSriovNetworks             []unstructured.Unstructured
	SriovNetworkNodePolicies     []unstructured.Unstructured
	AllSriovNetworkNodePolicies  []unstructured.Unstructured
	NetworkAttachmentDefinitions []nadClient.NetworkAttachmentDefinition
	ClusterOperators             []configv1.ClusterOperator
	IstioServiceMeshFound        bool
	ValidProtocolNames           []string
	DaemonsetFailedToSpawn       bool
	ScaleCrUnderTest             []ScaleObject
	StorageClassList             []storagev1.StorageClass
	ExecutedBy                   string
	PartnerName                  string
	CollectorAppPassword         string `json:"-"`
	CollectorAppEndpoint         string
	ConnectAPIKey                string `json:"-"`
	ConnectProjectID             string
	ConnectAPIBaseURL            string
	ConnectAPIProxyURL           string
	ConnectAPIProxyPort          string
	SkipPreflight                bool
}

type MachineConfig struct {
	*mcv1.MachineConfig
	Config struct {
		Systemd struct {
			Units []struct {
				Contents string `json:"contents"`
				Name     string `json:"name"`
			} `json:"units"`
		} `json:"systemd"`
	} `json:"config"`
}

// ErrNoMachineConfig is returned when a node has no MachineConfig (e.g. HyperShift).
var ErrNoMachineConfig = errors.New("no MachineConfig available")

type CniNetworkInterface struct {
	Name       string                 `json:"name"`
	Interface  string                 `json:"interface"`
	IPs        []string               `json:"ips"`
	Default    bool                   `json:"default"`
	DNS        map[string]interface{} `json:"dns"`
	DeviceInfo deviceInfo             `json:"device-info"`
}

type ScaleObject struct {
	Scale               CrScale
	GroupResourceSchema schema.GroupResource
}

type deviceInfo struct {
	Type    string `json:"type"`
	Version string `json:"version"`
	PCI     pci    `json:"pci"`
}

type pci struct {
	PciAddress string `json:"pci-address"`
}
type PreflightTest struct {
	Name        string
	Description string
	Remediation string
	Error       error
}

type PreflightResultsDB struct {
	Passed []PreflightTest
	Failed []PreflightTest
	Errors []PreflightTest
}

var (
	env    = TestEnvironment{}
	loaded = false
)

func deployDaemonSet(namespace string) error {
	k8sPrivilegedDs.SetDaemonSetClient(clientsholder.GetClientsHolder().K8sClient)

	dsImage := env.params.CertSuiteProbeImage
	if k8sPrivilegedDs.IsDaemonSetReady(DaemonSetName, namespace, dsImage) {
		return nil
	}

	matchLabels := make(map[string]string)
	matchLabels["name"] = DaemonSetName
	matchLabels["redhat-best-practices-for-k8s.com/app"] = DaemonSetName
	_, err := k8sPrivilegedDs.CreateDaemonSet(DaemonSetName, namespace, containerName, dsImage, matchLabels, probePodsTimeout,
		configuration.GetTestParameters().DaemonsetCPUReq,
		configuration.GetTestParameters().DaemonsetCPULim,
		configuration.GetTestParameters().DaemonsetMemReq,
		configuration.GetTestParameters().DaemonsetMemLim,
		corev1.PullIfNotPresent,
	)
	if err != nil {
		return fmt.Errorf("could not deploy certsuite daemonset, err=%w", err)
	}
	err = k8sPrivilegedDs.WaitDaemonsetReady(namespace, DaemonSetName, probePodsTimeout)
	if err != nil {
		return fmt.Errorf("timed out waiting for certsuite daemonset, err=%w", err)
	}

	return nil
}

// CleanupProbeDaemonset deletes the probe daemonset and its namespace if requested.
func CleanupProbeDaemonset(namespace string) error {
	k8sPrivilegedDs.SetDaemonSetClient(clientsholder.GetClientsHolder().K8sClient)

	log.Info("Cleaning up probe daemonset %q in namespace %q", DaemonSetName, namespace)
	err := k8sPrivilegedDs.DeleteDaemonSet(DaemonSetName, namespace)
	if err != nil {
		return fmt.Errorf("failed to delete probe daemonset %q in namespace %q: %w", DaemonSetName, namespace, err)
	}

	log.Info("Cleaning up namespace %q", namespace)
	err = k8sPrivilegedDs.DeleteNamespaceIfPresent(namespace)
	if err != nil {
		return fmt.Errorf("failed to delete namespace %q: %w", namespace, err)
	}

	log.Info("Probe daemonset cleanup completed")
	return nil
}

func buildTestEnvironment() { //nolint:funlen,gocyclo
	start := time.Now()
	env = TestEnvironment{}

	env.params = *configuration.GetTestParameters()
	config, err := configuration.LoadConfiguration(env.params.ConfigFile)
	if err != nil {
		log.Fatal("Cannot load configuration file: %v", err)
	}
	log.Debug("CERTSUITE configuration: %+v", config)

	// Wait for the probe pods to be ready before the autodiscovery starts.
	if err := deployDaemonSet(config.ProbeDaemonSetNamespace); err != nil {
		log.Error("The probe daemonset could not be deployed, err: %v", err)

		testParams := configuration.GetTestParameters()
		if testParams.RequireProbe {
			log.Fatal("--require-probe is set: aborting because the probe daemonset failed to deploy")
		}

		log.Warn("Probe daemonset failed to deploy. The following test categories will be SKIPPED: " +
			"Platform (SELinux, hugepages, boot params, sysctl, kernel taints, base image, hyperthreading), " +
			"Networking (ICMP connectivity, port usage), " +
			"Access Control (process count, SSH daemon detection), " +
			"Performance (CPU scheduling policy). " +
			"To abort on probe failure instead, use --require-probe")

		env.DaemonsetFailedToSpawn = true
	}

	data := autodiscover.DoAutoDiscover(&config)
	// OpenshiftVersion needs to be set asap, as other helper functions will use it here.
	env.OpenshiftVersion = data.OpenshiftVersion
	env.Config = config
	env.Crds = data.Crds
	env.AllInstallPlans = data.AllInstallPlans
	env.OperatorGroups, err = GetAllOperatorGroups()
	if err != nil {
		log.Fatal("Cannot get OperatorGroups: %v", err)
	}
	env.AllSubscriptions = data.AllSubscriptions
	env.AllCatalogSources = data.AllCatalogSources
	env.AllPackageManifests = data.AllPackageManifests
	env.AllOperators = createOperators(data.AllCsvs, data.AllSubscriptions, data.AllPackageManifests, data.AllInstallPlans, data.AllCatalogSources, false, true)
	env.ClusterOperators = data.ClusterOperators
	env.AllCsvs = data.AllCsvs
	env.AllOperatorsSummary = getSummaryAllOperators(env.AllOperators)
	env.AllCrds = data.AllCrds
	env.Namespaces = data.Namespaces
	env.Nodes = createNodes(data.Nodes.Items)
	env.IstioServiceMeshFound = data.IstioServiceMeshFound
	env.ValidProtocolNames = append(env.ValidProtocolNames, data.ValidProtocolNames...)
	for i := range data.AbnormalEvents {
		aEvent := NewEvent(&data.AbnormalEvents[i])
		env.AbnormalEvents = append(env.AbnormalEvents, &aEvent)
	}

	// Service accounts
	env.ServiceAccounts = data.ServiceAccounts
	env.AllServiceAccounts = data.AllServiceAccounts
	env.AllServiceAccountsMap = make(map[string]*corev1.ServiceAccount)
	for i := 0; i < len(data.AllServiceAccounts); i++ {
		mapIndex := data.AllServiceAccounts[i].Namespace + data.AllServiceAccounts[i].Name
		env.AllServiceAccountsMap[mapIndex] = data.AllServiceAccounts[i]
	}
	// Pods
	pods := data.Pods
	for i := 0; i < len(pods); i++ {
		aNewPod := NewPod(&pods[i])
		aNewPod.AllServiceAccountsMap = &env.AllServiceAccountsMap
		env.Pods = append(env.Pods, &aNewPod)
	}
	pods = data.AllPods
	for i := 0; i < len(pods); i++ {
		aNewPod := NewPod(&pods[i])
		aNewPod.AllServiceAccountsMap = &env.AllServiceAccountsMap
		env.AllPods = append(env.AllPods, &aNewPod)
	}
	env.ProbePods = make(map[string]*corev1.Pod)
	for i := 0; i < len(data.ProbePods); i++ {
		nodeName := data.ProbePods[i].Spec.NodeName
		env.ProbePods[nodeName] = &data.ProbePods[i]
	}

	env.PodStates = data.PodStates

	csvPods := []*Pod{}
	env.CSVToPodListMap = make(map[string][]*Pod)
	for csv, podList := range data.CSVToPodListMap {
		var pods []*Pod
		for i := 0; i < len(podList); i++ {
			aNewPod := NewPod(podList[i])
			aNewPod.AllServiceAccountsMap = &env.AllServiceAccountsMap
			aNewPod.IsOperator = true
			pods = append(pods, &aNewPod)
			log.Info("CSV: %v, Operator Pod: %v/%v", csv, podList[i].Namespace, podList[i].Name)
		}
		env.CSVToPodListMap[csv.String()] = pods
		csvPods = append(csvPods, pods...)
	}

	// Add operator pods to list of normal pods to test.
	addOperatorPodsToTestPods(csvPods, &env)

	// Best effort mode autodiscovery for operand pods.
	operandPods := []*Pod{}
	for _, pod := range data.OperandPods {
		aNewPod := NewPod(pod)
		aNewPod.AllServiceAccountsMap = &env.AllServiceAccountsMap
		aNewPod.IsOperand = true
		operandPods = append(operandPods, &aNewPod)
	}

	addOperandPodsToTestPods(operandPods, &env)
	// Add operator pods' containers to the list.
	for _, pod := range env.Pods {
		// Note: 'getPodContainers' is returning a filtered list of Container objects.
		env.Containers = append(env.Containers, getPodContainers(pod.Pod, true)...)
	}

	log.Info("Found pods in %d csvs", len(env.CSVToPodListMap))

	env.OCPStatus = data.OCPStatus
	env.K8sVersion = data.K8sVersion
	env.ResourceQuotas = data.ResourceQuotaItems
	env.PodDisruptionBudgets = data.PodDisruptionBudgets
	env.PersistentVolumes = data.PersistentVolumes
	env.PersistentVolumeClaims = data.PersistentVolumeClaims
	env.ClusterRoleBindings = data.ClusterRoleBindings
	env.RoleBindings = data.RoleBindings
	env.Roles = data.Roles
	env.Services = data.Services
	env.AllServices = data.AllServices
	env.NetworkPolicies = data.NetworkPolicies
	for _, nsHelmChartReleases := range data.HelmChartReleases {
		for _, helmChartRelease := range nsHelmChartReleases {
			if !isSkipHelmChart(helmChartRelease.Name, config.SkipHelmChartList) {
				env.HelmChartReleases = append(env.HelmChartReleases, helmChartRelease)
			}
		}
	}
	for i := range data.Deployments {
		aNewDeployment := &Deployment{
			&data.Deployments[i],
		}
		env.Deployments = append(env.Deployments, aNewDeployment)
	}
	for i := range data.StatefulSet {
		aNewStatefulSet := &StatefulSet{
			&data.StatefulSet[i],
		}
		env.StatefulSets = append(env.StatefulSets, aNewStatefulSet)
	}

	env.ScaleCrUnderTest = updateCrUnderTest(data.ScaleCrUnderTest)
	env.HorizontalScaler = data.Hpas
	env.StorageClassList = data.StorageClasses

	env.ExecutedBy = data.ExecutedBy
	env.PartnerName = data.PartnerName
	env.CollectorAppPassword = data.CollectorAppPassword
	env.CollectorAppEndpoint = data.CollectorAppEndpoint
	env.ConnectAPIKey = data.ConnectAPIKey
	env.ConnectProjectID = data.ConnectProjectID
	env.ConnectAPIProxyURL = data.ConnectAPIProxyURL
	env.ConnectAPIProxyPort = data.ConnectAPIProxyPort
	env.ConnectAPIBaseURL = data.ConnectAPIBaseURL

	operators := createOperators(data.Csvs, data.AllSubscriptions, data.AllPackageManifests,
		data.AllInstallPlans, data.AllCatalogSources, false, true)
	env.Operators = operators
	log.Info("Operators found: %d", len(env.Operators))
	// SR-IOV
	env.SriovNetworks = data.SriovNetworks
	env.SriovNetworkNodePolicies = data.SriovNetworkNodePolicies
	env.AllSriovNetworks = data.AllSriovNetworks
	env.AllSriovNetworkNodePolicies = data.AllSriovNetworkNodePolicies
	env.NetworkAttachmentDefinitions = data.NetworkAttachmentDefinitions
	for _, pod := range env.Pods {
		isCreatedByDeploymentConfig, err := pod.CreatedByDeploymentConfig()
		if err != nil {
			log.Warn("Pod %q failed to get parent resource: %v", pod, err)
			continue
		}

		if isCreatedByDeploymentConfig {
			log.Warn("Pod %q has been deployed using a DeploymentConfig, please use Deployment or StatefulSet instead.", pod.String())
		}
	}

	log.Info("Completed the test environment build process in %.2f seconds", time.Since(start).Seconds())
}

func updateCrUnderTest(scaleCrUnderTest []autodiscover.ScaleObject) []ScaleObject {
	var scaleCrUndeTestTemp []ScaleObject
	for i := range scaleCrUnderTest {
		aNewScaleCrUnderTest := ScaleObject{Scale: CrScale{scaleCrUnderTest[i].Scale},
			GroupResourceSchema: scaleCrUnderTest[i].GroupResourceSchema}
		scaleCrUndeTestTemp = append(scaleCrUndeTestTemp, aNewScaleCrUnderTest)
	}
	return scaleCrUndeTestTemp
}

// getPodContainers returns the containers evaluated for a pod.
//
// Istio 1.27 injects istio-proxy as a native sidecar: an init container with
// restartPolicy Always, and records its status under initContainerStatuses.
// That container is included here so service-mesh detection and the Istio port
// exemptions see it. The ignore list still drops it from the graded container
// list, matching a proxy injected as a regular container. One-shot init
// containers, including istio-validation, stay out of the list.
func getPodContainers(aPod *corev1.Pod, useIgnoreList bool) []*Container {
	containers := collectContainers(aPod, containerPtrs(aPod.Spec.Containers), aPod.Status.ContainerStatuses, useIgnoreList)
	for _, sidecar := range collectContainers(aPod, istioNativeSidecarPtrs(aPod), aPod.Status.InitContainerStatuses, useIgnoreList) {
		if !containerListHasName(containers, sidecar.Name) {
			containers = append(containers, sidecar)
		}
	}
	return containers
}

func containerPtrs(containers []corev1.Container) []*corev1.Container {
	ptrs := make([]*corev1.Container, len(containers))
	for i := range containers {
		ptrs[i] = &containers[i]
	}
	return ptrs
}

func istioNativeSidecarPtrs(aPod *corev1.Pod) []*corev1.Container {
	var sidecars []*corev1.Container
	for i := range aPod.Spec.InitContainers {
		container := &aPod.Spec.InitContainers[i]
		if isIstioNativeSidecar(container) {
			sidecars = append(sidecars, container)
		}
	}
	return sidecars
}

func isIstioNativeSidecar(container *corev1.Container) bool {
	return container.Name == IstioProxyContainerName &&
		container.RestartPolicy != nil &&
		*container.RestartPolicy == corev1.ContainerRestartPolicyAlways
}

func containerListHasName(containers []*Container, name string) bool {
	for _, container := range containers {
		if container.Name == name {
			return true
		}
	}
	return false
}

func collectContainers(aPod *corev1.Pod, specs []*corev1.Container, statuses []corev1.ContainerStatus, useIgnoreList bool) []*Container {
	containerList := make([]*Container, 0, len(specs))
	for _, cut := range specs {
		cutStatus := containerStatusByName(statuses, cut.Name)
		aRuntime, uid := GetRuntimeUID(&cutStatus)
		container := Container{Podname: aPod.Name, Namespace: aPod.Namespace,
			NodeName: aPod.Spec.NodeName, Container: cut, Status: cutStatus, Runtime: aRuntime, UID: uid,
			ContainerImageIdentifier: buildContainerImageSource(cut.Image, cutStatus.ImageID)}

		// Warn if readiness probe did not succeeded yet.
		if !cutStatus.Ready {
			log.Warn("Container %q is not ready yet.", &container)
		}

		// Warn if container state is not running.
		if state := &cutStatus.State; state.Running == nil {
			reason := ""
			switch {
			case state.Waiting != nil:
				reason = "waiting - " + state.Waiting.Reason
			case state.Terminated != nil:
				reason = "terminated - " + state.Terminated.Reason
			default:
				// When no state was explicitly set, it's assumed to be in "waiting state".
				reason = "waiting state reason unknown"
			}

			log.Warn("Container %q is not running (reason: %s, restarts %d): some test cases might fail.",
				&container, reason, cutStatus.RestartCount)
		}

		// Build slices of containers based on whether or not we are "ignoring" them or not.
		if useIgnoreList && container.HasIgnoredContainerName() {
			continue
		}
		containerList = append(containerList, &container)
	}
	return containerList
}

func containerStatusByName(statuses []corev1.ContainerStatus, name string) corev1.ContainerStatus {
	for i := range statuses {
		if statuses[i].Name == name {
			return statuses[i]
		}
	}
	return corev1.ContainerStatus{}
}

func isSkipHelmChart(helmName string, skipHelmChartList []configuration.SkipHelmChartList) bool {
	if len(skipHelmChartList) == 0 {
		return false
	}
	for _, helm := range skipHelmChartList {
		if helmName == helm.Name {
			log.Info("Helm chart with name %s was skipped", helmName)
			return true
		}
	}
	return false
}

func GetTestEnvironment() TestEnvironment {
	if !loaded {
		buildTestEnvironment()
		loaded = true
	}
	return env
}

func IsOCPCluster() bool {
	return env.OpenshiftVersion != autodiscover.NonOpenshiftClusterVersion
}

func buildContainerImageSource(urlImage, urlImageID string) (source ContainerImageIdentifier) {
	const regexImageWithTag = `^([^/]*)/*([^@]*):(.*)`
	const regexImageDigest = `^([^/]*)/(.*)@(.*:.*)`

	// get image repository, Name and tag if present
	re := regexp.MustCompile(regexImageWithTag)
	match := re.FindStringSubmatch(urlImage)

	if match != nil {
		if match[2] != "" {
			source.Registry = match[1]
			source.Repository = match[2]
			source.Tag = match[3]
		} else {
			source.Repository = match[1]
			source.Tag = match[3]
		}
	}

	// get image Digest based on imageID only
	re = regexp.MustCompile(regexImageDigest)
	match = re.FindStringSubmatch(urlImageID)

	if match != nil {
		source.Digest = match[3]
	}

	log.Debug("Parsed image, repo: %s, name:%s, tag: %s, digest: %s",
		source.Registry,
		source.Repository,
		source.Tag,
		source.Digest)

	return source
}

func GetRuntimeUID(cs *corev1.ContainerStatus) (runtime, uid string) {
	split := strings.Split(cs.ContainerID, "://")
	if len(split) > 0 {
		uid = split[len(split)-1]
		runtime = split[0]
	}
	return runtime, uid
}

// GetPodIPsPerNet gets the IPs of a pod.
// CNI annotation "k8s.v1.cni.cncf.io/networks-status".
// Returns (ips, error).
func GetPodIPsPerNet(annotation string) (ips map[string]CniNetworkInterface, err error) {
	// This is a map indexed with the network name (network attachment) and
	// listing all the IPs created in this subnet and belonging to the pod namespace
	// The list of ips pr net is parsed from the content of the "k8s.v1.cni.cncf.io/networks-status" annotation.
	ips = make(map[string]CniNetworkInterface)

	// Sanity check: if the annotation is missing or empty, return empty result without error
	if strings.TrimSpace(annotation) == "" {
		return ips, nil
	}

	var cniInfo []CniNetworkInterface
	err = json.Unmarshal([]byte(annotation), &cniInfo)
	if err != nil {
		return nil, fmt.Errorf("could not unmarshal network-status annotation, err: %w", err)
	}
	// If this is the default interface, skip it as it is tested separately
	// Otherwise add all non default interfaces
	for _, cniInterface := range cniInfo {
		if !cniInterface.Default {
			ips[cniInterface.Name] = cniInterface
		}
	}
	return ips, nil
}

func GetPciPerPod(annotation string) (pciAddr []string, err error) {
	// Sanity check: if the annotation is missing or empty, return empty result without error
	if strings.TrimSpace(annotation) == "" {
		return []string{}, nil
	}

	var cniInfo []CniNetworkInterface
	err = json.Unmarshal([]byte(annotation), &cniInfo)
	if err != nil {
		return nil, fmt.Errorf("could not unmarshal network-status annotation, err: %w", err)
	}
	for _, cniInterface := range cniInfo {
		if cniInterface.DeviceInfo.PCI.PciAddress != "" {
			pciAddr = append(pciAddr, cniInterface.DeviceInfo.PCI.PciAddress)
		}
	}
	return pciAddr, nil
}

func (env *TestEnvironment) NewPerNodeMutexMap() map[string]*sync.Mutex {
	m := make(map[string]*sync.Mutex, len(env.Nodes))
	for _, node := range env.Nodes {
		m[node.Data.Name] = &sync.Mutex{}
	}
	return m
}

func (env *TestEnvironment) SetNeedsRefresh() {
	loaded = false
}

func (env *TestEnvironment) IsIntrusive() bool {
	return env.params.Intrusive
}

func (env *TestEnvironment) IsPreflightInsecureAllowed() bool {
	return env.params.AllowPreflightInsecure
}

func (env *TestEnvironment) GetDockerConfigFile() string {
	return env.params.PfltDockerconfig
}

func (env *TestEnvironment) GetOfflineDBPath() string {
	return env.params.OfflineDB
}

func (env *TestEnvironment) GetWorkerCount() int {
	workerCount := 0
	for _, e := range env.Nodes {
		if e.IsWorkerNode() {
			workerCount++
		}
	}
	return workerCount
}

func (env *TestEnvironment) GetMasterCount() int {
	masterCount := 0
	for _, e := range env.Nodes {
		if e.IsControlPlaneNode() {
			masterCount++
		}
	}
	return masterCount
}

func (env *TestEnvironment) IsSNO() bool {
	return len(env.Nodes) == 1
}

// GetWorkerZoneCount returns the number of unique zones that worker nodes are distributed across.
// This is used for zone-aware PDB validation to ensure workloads can survive zone failures.
func (env *TestEnvironment) GetWorkerZoneCount() int {
	zones := make(map[string]struct{})
	for _, node := range env.Nodes {
		if node.IsWorkerNode() {
			if zone, ok := node.Data.Labels[ZoneTopologyKey]; ok && zone != "" {
				zones[zone] = struct{}{}
			}
		}
	}
	// If no zones found (e.g., single-zone cluster or no zone labels), return 1
	if len(zones) == 0 {
		return 1
	}
	return len(zones)
}

func getMachineConfig(mcName string, machineConfigs map[string]MachineConfig) (MachineConfig, error) {
	client := clientsholder.GetClientsHolder()

	// Check whether we had already downloaded and parsed that machineConfig resource.
	if mc, exists := machineConfigs[mcName]; exists {
		return mc, nil
	}

	nodeMc, err := client.MachineCfg.MachineconfigurationV1().MachineConfigs().Get(context.TODO(), mcName, metav1.GetOptions{})
	if err != nil {
		return MachineConfig{}, fmt.Errorf("failed to get machine config %s: %w", mcName, err)
	}

	mc := MachineConfig{
		MachineConfig: nodeMc,
	}

	err = json.Unmarshal(nodeMc.Spec.Config.Raw, &mc.Config)
	if err != nil {
		return MachineConfig{}, fmt.Errorf("failed to unmarshal mc's Config field, err: %w", err)
	}

	return mc, nil
}

func createNodes(nodes []corev1.Node) map[string]Node {
	wrapperNodes := map[string]Node{}

	// machineConfigs is a helper map to avoid download & process the same mc twice.
	machineConfigs := map[string]MachineConfig{}
	for i := range nodes {
		node := &nodes[i]

		if !IsOCPCluster() {
			// Avoid getting Mc info for non ocp clusters.
			wrapperNodes[node.Name] = Node{Data: node}
			log.Warn("Non-OCP cluster detected. MachineConfig retrieval for node %q skipped.", node.Name)
			continue
		}

		// Not all OCP clusters expose MachineConfig on nodes (e.g. hosted control planes).
		// Keep the node without Mc — do not assume MCO.
		mcName, exists := node.Annotations["machineconfiguration.openshift.io/currentConfig"]
		if !exists {
			log.Warn("Failed to get machineConfig name for node %q; keeping node without MachineConfig", node.Name)
			wrapperNodes[node.Name] = Node{Data: node}
			continue
		}
		log.Info("Node %q - mc name %q", node.Name, mcName)
		mc, err := getMachineConfig(mcName, machineConfigs)
		if err != nil {
			log.Warn("Failed to get machineConfig %q, err: %v; keeping node without MachineConfig", mcName, err)
			wrapperNodes[node.Name] = Node{Data: node}
			continue
		}

		wrapperNodes[node.Name] = Node{
			Data: node,
			Mc:   mc,
		}
	}

	return wrapperNodes
}
func (env *TestEnvironment) GetBaremetalNodes() []Node {
	var baremetalNodes []Node
	for _, node := range env.Nodes {
		if strings.HasPrefix(node.Data.Spec.ProviderID, "baremetalhost://") {
			baremetalNodes = append(baremetalNodes, node)
		}
	}
	return baremetalNodes
}

func GetPreflightResultsDB(results *plibRuntime.Results) PreflightResultsDB {
	resultsDB := PreflightResultsDB{}
	for _, res := range results.Passed {
		test := PreflightTest{Name: res.Name(), Description: res.Metadata().Description, Remediation: res.Help().Suggestion}
		resultsDB.Passed = append(resultsDB.Passed, test)
	}
	for _, res := range results.Failed {
		test := PreflightTest{Name: res.Name(), Description: res.Metadata().Description, Remediation: res.Help().Suggestion}
		resultsDB.Failed = append(resultsDB.Failed, test)
	}
	for _, res := range results.Errors {
		test := PreflightTest{Name: res.Name(), Description: res.Metadata().Description, Remediation: res.Help().Suggestion, Error: res.Error()}
		resultsDB.Errors = append(resultsDB.Errors, test)
	}

	return resultsDB
}
