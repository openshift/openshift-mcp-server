package mcp

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/containers/kubernetes-mcp-server/internal/test"
	configuration "github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/config/configtest"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	mg "github.com/containers/kubernetes-mcp-server/pkg/ocp/mustgather"
	netedgeToolset "github.com/containers/kubernetes-mcp-server/pkg/toolsets/netedge"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

type netEdgeToolGroups struct {
	route         []string
	configMap     []string
	endpointSlice []string
	pod           []string
	probes        []string
	all           []string
}

func netEdgeTools(toolsetName string) netEdgeToolGroups {
	groups := netEdgeToolGroups{
		route:         []string{toolsetName + "_query_prometheus", "inspect_route"},
		configMap:     []string{"get_coredns_config"},
		endpointSlice: []string{"get_service_endpoints"},
		pod:           []string{"exec_dns_in_pod", "get_router_config", "get_router_info", "get_router_sessions"},
		probes:        []string{"probe_dns_local", "probe_http"},
	}
	groups.all = slices.Concat(groups.route, groups.configMap, groups.endpointSlice, groups.pod, groups.probes)
	return groups
}

func (s *ToolsetsSuite) configureNetEdgeCatalog(kubeconfig string, filtering bool) {
	s.Cfg = configuration.BaseDefault()
	s.Cfg.KubeConfig.SetForTest(kubeconfig)
	test.ApplyEnvtestClientLimits(s.Cfg)

	toolsetName := (&netedgeToolset.Toolset{}).GetName()
	enabled := append([]string(nil), s.Cfg.Toolsets.Get()...)
	if !slices.Contains(enabled, toolsetName) {
		enabled = append(enabled, toolsetName)
	}
	s.Cfg.Toolsets.SetForTest(enabled)
	s.Cfg.EnableTargetCompatibilityToolFilters.SetForTest(filtering)
}

func (s *ToolsetsSuite) listNetEdgeToolNames() map[string]struct{} {
	result, err := s.ListTools()
	s.Require().NoError(err)
	s.Require().NotNil(result)

	groups := netEdgeTools((&netedgeToolset.Toolset{}).GetName())
	known := stringSet(groups.all)
	actual := make(map[string]struct{}, len(groups.all))
	for _, tool := range result.Tools {
		if _, isNetEdge := known[tool.Name]; !isNetEdge {
			continue
		}
		_, duplicate := actual[tool.Name]
		s.Require().False(duplicate, "NetEdge tool %s must be registered only once", tool.Name)
		actual[tool.Name] = struct{}{}
	}
	return actual
}

func (s *ToolsetsSuite) requireNetEdgeCatalog(absent []string) {
	groups := netEdgeTools((&netedgeToolset.Toolset{}).GetName())
	expected := stringSet(groups.all)
	for _, name := range absent {
		delete(expected, name)
	}
	s.Equal(expected, s.listNetEdgeToolNames())
	for _, probe := range groups.probes {
		s.Contains(expected, probe, "local probe %s must remain visible", probe)
	}
}

func stringSet(values []string) map[string]struct{} {
	ret := make(map[string]struct{}, len(values))
	for _, value := range values {
		ret[value] = struct{}{}
	}
	return ret
}

func newNetEdgeDiscoveryFixture(coreKinds []string, groupVersions map[string][]string) *test.DiscoveryClientHandler {
	handler := test.NewDiscoveryClientHandler()
	handler.APIResourceLists[0].APIResources = apiResources(coreKinds)
	for groupVersion, kinds := range groupVersions {
		handler.APIResourceLists = append(handler.APIResourceLists, metav1.APIResourceList{
			GroupVersion: groupVersion,
			APIResources: apiResources(kinds),
		})
	}
	return handler
}

func apiResources(kinds []string) []metav1.APIResource {
	resources := make([]metav1.APIResource, 0, len(kinds))
	for _, kind := range kinds {
		resources = append(resources, metav1.APIResource{
			Name: strings.ToLower(kind) + "s",
			Kind: kind,
		})
	}
	return resources
}

func allNetEdgeDiscovery() *test.DiscoveryClientHandler {
	return newNetEdgeDiscoveryFixture(
		[]string{"Pod", "ConfigMap"},
		map[string][]string{
			"route.openshift.io/v1": {"Route"},
			"discovery.k8s.io/v1":   {"EndpointSlice"},
		},
	)
}

func (s *ToolsetsSuite) useNetEdgeFixture(handler http.Handler, filtering bool) {
	s.ResetHandlers()
	s.Handle(handler)
	s.configureNetEdgeCatalog(s.KubeconfigFile(s.T()), filtering)
	s.InitMcpClient()
}

func discoveryStatusWrapper(base http.Handler, path string, status metav1.Status) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != path {
			base.ServeHTTP(w, req)
			return
		}
		w.Header().Set("Content-Type", runtime.ContentTypeJSON)
		w.WriteHeader(int(status.Code))
		test.WriteObject(w, &status)
	})
}

func kubeconfigForNetEdgeMockServers(t *testing.T, currentContext string, servers map[string]*test.MockServer) string {
	t.Helper()
	cfg := clientcmdapi.NewConfig()
	for name, server := range servers {
		cluster := clientcmdapi.NewCluster()
		cluster.Server = server.Config().Host
		cfg.Clusters[name] = cluster
		cfg.AuthInfos[name] = clientcmdapi.NewAuthInfo()
		ctx := clientcmdapi.NewContext()
		ctx.Cluster = name
		ctx.AuthInfo = name
		cfg.Contexts[name] = ctx
	}
	cfg.CurrentContext = currentContext
	return test.KubeconfigFile(t, cfg)
}

func (s *ToolsetsSuite) TestNetEdgeAllRequirementsPresentAndBoundariesRemainUngated() {
	s.Run("all exact top-level GVKs are sufficient", func() {
		s.useNetEdgeFixture(allNetEdgeDiscovery(), true)
		s.requireNetEdgeCatalog(nil)
	})
}

func (s *ToolsetsSuite) TestNetEdgeConfirmedAbsenceHidesOnlyDependentTools() {
	groups := netEdgeTools((&netedgeToolset.Toolset{}).GetName())
	testCases := []struct {
		name          string
		coreKinds     []string
		groupVersions map[string][]string
		absent        []string
	}{
		{
			name:      "Route Kind missing from exact group version",
			coreKinds: []string{"Pod", "ConfigMap"},
			groupVersions: map[string][]string{
				"route.openshift.io/v1": {"Unrelated"},
				"discovery.k8s.io/v1":   {"EndpointSlice"},
			},
			absent: groups.route,
		},
		{
			name:      "ConfigMap missing from core v1",
			coreKinds: []string{"Pod"},
			groupVersions: map[string][]string{
				"route.openshift.io/v1": {"Route"},
				"discovery.k8s.io/v1":   {"EndpointSlice"},
			},
			absent: groups.configMap,
		},
		{
			name:      "EndpointSlice Kind missing from exact group version",
			coreKinds: []string{"Pod", "ConfigMap"},
			groupVersions: map[string][]string{
				"route.openshift.io/v1": {"Route"},
				"discovery.k8s.io/v1":   {"Unrelated"},
			},
			absent: groups.endpointSlice,
		},
		{
			name:      "Pod missing from core v1",
			coreKinds: []string{"ConfigMap"},
			groupVersions: map[string][]string{
				"route.openshift.io/v1": {"Route"},
				"discovery.k8s.io/v1":   {"EndpointSlice"},
			},
			absent: groups.pod,
		},
		{
			name:      "required core Kinds both missing",
			coreKinds: []string{"Node"},
			groupVersions: map[string][]string{
				"route.openshift.io/v1": {"Route"},
				"discovery.k8s.io/v1":   {"EndpointSlice"},
			},
			absent: slices.Concat(groups.configMap, groups.pod),
		},
		{
			name:      "Route exact version missing while alternate is served",
			coreKinds: []string{"Pod", "ConfigMap"},
			groupVersions: map[string][]string{
				"route.openshift.io/v1beta1": {"Route"},
				"discovery.k8s.io/v1":        {"EndpointSlice"},
			},
			absent: groups.route,
		},
		{
			name:      "EndpointSlice exact version missing while alternate is served",
			coreKinds: []string{"Pod", "ConfigMap"},
			groupVersions: map[string][]string{
				"route.openshift.io/v1":    {"Route"},
				"discovery.k8s.io/v1beta1": {"EndpointSlice"},
			},
			absent: groups.endpointSlice,
		},
		{
			name:      "Route API group missing",
			coreKinds: []string{"Pod", "ConfigMap"},
			groupVersions: map[string][]string{
				"discovery.k8s.io/v1": {"EndpointSlice"},
			},
			absent: groups.route,
		},
		{
			name:      "EndpointSlice API group missing",
			coreKinds: []string{"Pod", "ConfigMap"},
			groupVersions: map[string][]string{
				"route.openshift.io/v1": {"Route"},
			},
			absent: groups.endpointSlice,
		},
		{
			name: "Route Kind in wrong API group is insufficient", coreKinds: []string{"Pod", "ConfigMap"},
			groupVersions: map[string][]string{"other.example.io/v1": {"Route"}, "discovery.k8s.io/v1": {"EndpointSlice"}},
			absent:        groups.route,
		},
		{
			name: "EndpointSlice Kind in wrong API group is insufficient", coreKinds: []string{"Pod", "ConfigMap"},
			groupVersions: map[string][]string{"route.openshift.io/v1": {"Route"}, "other.example.io/v1": {"EndpointSlice"}},
			absent:        groups.endpointSlice,
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, func() {
			s.useNetEdgeFixture(newNetEdgeDiscoveryFixture(tc.coreKinds, tc.groupVersions), true)
			s.requireNetEdgeCatalog(tc.absent)
		})
	}
}

func (s *ToolsetsSuite) TestNetEdgeMixedTargetsUseAnyTargetSupport() {
	s.Run("support split across targets keeps all tools visible", func() {
		targetA := test.NewMockServer()
		s.T().Cleanup(targetA.Close)
		targetA.Handle(newNetEdgeDiscoveryFixture(
			[]string{"ConfigMap"},
			map[string][]string{"route.openshift.io/v1": {"Route"}},
		))

		targetB := test.NewMockServer()
		s.T().Cleanup(targetB.Close)
		targetB.Handle(newNetEdgeDiscoveryFixture(
			[]string{"Pod"},
			map[string][]string{"discovery.k8s.io/v1": {"EndpointSlice"}},
		))

		kubeconfig := kubeconfigForNetEdgeMockServers(s.T(), "a", map[string]*test.MockServer{
			"a": targetA,
			"b": targetB,
		})
		s.configureNetEdgeCatalog(kubeconfig, true)
		s.InitMcpClient()
		s.requireNetEdgeCatalog(nil)
	})
}

func (s *ToolsetsSuite) TestNetEdgeAllTargetsMissingRequirementHidesOnlyDependentTools() {
	groups := netEdgeTools((&netedgeToolset.Toolset{}).GetName())
	testCases := []struct {
		name          string
		coreKinds     []string
		groupVersions map[string][]string
		absent        []string
	}{
		{
			name:      "Route",
			coreKinds: []string{"Pod", "ConfigMap"},
			groupVersions: map[string][]string{
				"discovery.k8s.io/v1": {"EndpointSlice"},
			},
			absent: groups.route,
		},
		{
			name:      "ConfigMap",
			coreKinds: []string{"Pod"},
			groupVersions: map[string][]string{
				"route.openshift.io/v1": {"Route"},
				"discovery.k8s.io/v1":   {"EndpointSlice"},
			},
			absent: groups.configMap,
		},
		{
			name:      "EndpointSlice",
			coreKinds: []string{"Pod", "ConfigMap"},
			groupVersions: map[string][]string{
				"route.openshift.io/v1": {"Route"},
			},
			absent: groups.endpointSlice,
		},
		{
			name:      "Pod",
			coreKinds: []string{"ConfigMap"},
			groupVersions: map[string][]string{
				"route.openshift.io/v1": {"Route"},
				"discovery.k8s.io/v1":   {"EndpointSlice"},
			},
			absent: groups.pod,
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, func() {
			a := test.NewMockServer()
			s.T().Cleanup(a.Close)
			a.Handle(newNetEdgeDiscoveryFixture(tc.coreKinds, tc.groupVersions))
			b := test.NewMockServer()
			s.T().Cleanup(b.Close)
			b.Handle(newNetEdgeDiscoveryFixture(tc.coreKinds, tc.groupVersions))

			kubeconfig := kubeconfigForNetEdgeMockServers(s.T(), "a", map[string]*test.MockServer{"a": a, "b": b})
			s.configureNetEdgeCatalog(kubeconfig, true)
			s.InitMcpClient()
			s.requireNetEdgeCatalog(tc.absent)
		})
	}
}

func (s *ToolsetsSuite) TestNetEdgeForbiddenDiscoveryFailsOpen() {
	groups := netEdgeTools((&netedgeToolset.Toolset{}).GetName())
	testCases := []struct {
		name         string
		path         string
		groupVersion string
		affected     []string
	}{
		{name: "Route", path: "/apis/route.openshift.io/v1", groupVersion: "route.openshift.io/v1", affected: groups.route},
		{name: "EndpointSlice", path: "/apis/discovery.k8s.io/v1", groupVersion: "discovery.k8s.io/v1", affected: groups.endpointSlice},
		{name: "core", path: "/api/v1", groupVersion: "v1", affected: slices.Concat(groups.configMap, groups.pod)},
	}

	for _, tc := range testCases {
		s.Run(tc.name, func() {
			status := metav1.Status{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
				Status:   metav1.StatusFailure,
				Code:     http.StatusForbidden,
				Reason:   metav1.StatusReasonForbidden,
				Message:  "discovery forbidden",
			}
			handler := discoveryStatusWrapper(allNetEdgeDiscovery(), tc.path, status)
			s.ResetHandlers()
			s.Handle(handler)

			client, err := discovery.NewDiscoveryClientForConfig(s.Config())
			s.Require().NoError(err)
			_, err = client.ServerResourcesForGroupVersion(tc.groupVersion)
			s.Require().Error(err)
			s.True(apierrors.IsForbidden(err), "lower-level discovery must distinguish Forbidden from confirmed absence")

			s.configureNetEdgeCatalog(s.KubeconfigFile(s.T()), true)
			s.InitMcpClient()
			s.requireNetEdgeCatalog(nil)
			actual := s.listNetEdgeToolNames()
			for _, name := range tc.affected {
				s.Contains(actual, name)
			}
		})
	}
}

func (s *ToolsetsSuite) TestNetEdgeFilteringDisabledPreservesFullCatalog() {
	s.Run("all tools remain visible without any required GVK", func() {
		handler := newNetEdgeDiscoveryFixture(nil, nil)
		s.useNetEdgeFixture(handler, false)
		s.requireNetEdgeCatalog(nil)
	})
}

type netEdgeCatalogProvider struct {
	kubernetes.Provider
	targets        []string
	enumerationErr error
	deriveErr      error
	derivations    atomic.Int64
}

func (provider *netEdgeCatalogProvider) GetTargets(context.Context) ([]string, error) {
	return provider.targets, provider.enumerationErr
}

func (provider *netEdgeCatalogProvider) GetDerivedKubernetes(ctx context.Context, target string) (*kubernetes.Kubernetes, error) {
	provider.derivations.Add(1)
	if provider.deriveErr != nil {
		return nil, provider.deriveErr
	}
	return provider.Provider.GetDerivedKubernetes(ctx, target)
}

func (s *ToolsetsSuite) TestNetEdgeTargetEnumerationAndDerivationBoundaries() {
	groups := netEdgeTools((&netedgeToolset.Toolset{}).GetName())
	cases := []struct {
		name           string
		empty          bool
		enumerationErr error
		deriveErr      error
		filtering      bool
		absent         []string
	}{
		{name: "empty managed target set hides cluster tools", empty: true, filtering: true, absent: slices.Concat(groups.route, groups.configMap, groups.endpointSlice, groups.pod)},
		{name: "target enumeration failure fails open", enumerationErr: errors.New("target enumeration unavailable"), filtering: true},
		{name: "derived client failure fails open", deriveErr: errors.New("derived client unavailable"), filtering: true},
		{name: "derived client NotFound confirms absence", deriveErr: apierrors.NewNotFound(schema.GroupResource{Resource: "targets"}, "missing"), filtering: true, absent: slices.Concat(groups.route, groups.configMap, groups.endpointSlice, groups.pod)},
		{name: "cache NotFound confirms absence", deriveErr: memory.ErrCacheNotFound, filtering: true, absent: slices.Concat(groups.route, groups.configMap, groups.endpointSlice, groups.pod)},
		{name: "disabled filters never derive compatibility clients", deriveErr: errors.New("must not be called"), filtering: false},
	}
	for _, testCase := range cases {
		s.Run(testCase.name, func() {
			s.ResetHandlers()
			s.Handle(allNetEdgeDiscovery())
			s.configureNetEdgeCatalog(s.KubeconfigFile(s.T()), testCase.filtering)
			base, err := kubernetes.NewProvider(s.T().Context(), s.Cfg)
			s.Require().NoError(err)
			targets, err := base.GetTargets(s.T().Context())
			s.Require().NoError(err)
			if testCase.empty {
				targets = nil
			}
			provider := &netEdgeCatalogProvider{Provider: base, targets: targets, enumerationErr: testCase.enumerationErr, deriveErr: testCase.deriveErr}
			s.mcpServer, err = NewServer(s.T().Context(), Configuration{Config: s.Cfg}, provider)
			s.Require().NoError(err)
			s.McpClient = test.NewMcpClient(s.T(), s.mcpServer.ServeHTTP())
			s.requireNetEdgeCatalog(testCase.absent)
			if !testCase.filtering {
				s.Zero(provider.derivations.Load(), "disabled filtering must not inspect any target")
			}
		})
	}
}

func (s *ToolsetsSuite) TestNetEdgeMixedAbsenceAndDiscoveryErrors() {
	for _, path := range []string{"/apis/route.openshift.io/v1", "/apis/discovery.k8s.io/v1", "/api/v1"} {
		for _, statusCode := range []int{http.StatusForbidden, http.StatusInternalServerError} {
			s.Run(fmt.Sprintf("%s/%d", path, statusCode), func() {
				missing := test.NewMockServer()
				s.T().Cleanup(missing.Close)
				missing.Handle(newNetEdgeDiscoveryFixture(nil, nil))
				unknown := test.NewMockServer()
				s.T().Cleanup(unknown.Close)
				reason := metav1.StatusReasonInternalError
				if statusCode == http.StatusForbidden {
					reason = metav1.StatusReasonForbidden
				}
				unknown.Handle(discoveryStatusWrapper(allNetEdgeDiscovery(), path, metav1.Status{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}, Status: metav1.StatusFailure,
					Code: int32(statusCode), Reason: reason, Message: "discovery unavailable",
				}))
				s.configureNetEdgeCatalog(kubeconfigForNetEdgeMockServers(s.T(), "missing", map[string]*test.MockServer{"missing": missing, "unknown": unknown}), true)
				s.InitMcpClient()
				s.requireNetEdgeCatalog(nil)
			})
		}
	}
}

func (s *ToolsetsSuite) TestNetEdgePositiveTargetWinsOverDiscoveryErrors() {
	s.Run("nondefault support wins over unknown default target", func() {
		unknown := test.NewMockServer()
		s.T().Cleanup(unknown.Close)
		unknown.Handle(discoveryStatusWrapper(allNetEdgeDiscovery(), "/apis/route.openshift.io/v1", metav1.Status{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}, Status: metav1.StatusFailure,
			Code: http.StatusForbidden, Reason: metav1.StatusReasonForbidden, Message: "discovery forbidden",
		}))
		present := test.NewMockServer()
		s.T().Cleanup(present.Close)
		present.Handle(allNetEdgeDiscovery())
		s.configureNetEdgeCatalog(kubeconfigForNetEdgeMockServers(s.T(), "unknown", map[string]*test.MockServer{"unknown": unknown, "present": present}), true)
		s.InitMcpClient()
		s.requireNetEdgeCatalog(nil)
	})
}

func (s *ToolsetsSuite) TestNetEdgeCoreRequirementsHaveExactGroupAndVersion() {
	groups := netEdgeTools((&netedgeToolset.Toolset{}).GetName())
	for _, groupVersion := range []string{"v2", "other.example.io/v1"} {
		s.Run(groupVersion, func() {
			handler := newNetEdgeDiscoveryFixture([]string{"Node"}, map[string][]string{
				"route.openshift.io/v1": {"Route"}, "discovery.k8s.io/v1": {"EndpointSlice"},
				groupVersion: {"Pod", "ConfigMap"},
			})
			var discoveryHandler http.Handler = handler
			if groupVersion == "v2" {
				handler.APIResourceLists = slices.DeleteFunc(handler.APIResourceLists, func(list metav1.APIResourceList) bool { return list.GroupVersion == "v2" })
				legacy := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					switch request.URL.Path {
					case "/api":
						test.WriteObject(writer, &metav1.APIVersions{Versions: []string{"v2"}})
					case "/api/v2":
						test.WriteObject(writer, &metav1.APIResourceList{GroupVersion: "v2", APIResources: apiResources([]string{"Pod", "ConfigMap"})})
					default:
						handler.ServeHTTP(writer, request)
					}
				})
				discoveryHandler = discoveryStatusWrapper(legacy, "/api/v1", metav1.Status{
					TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}, Status: metav1.StatusFailure,
					Code: http.StatusNotFound, Reason: metav1.StatusReasonNotFound, Message: "core v1 not served",
				})
			}
			s.useNetEdgeFixture(discoveryHandler, true)
			s.requireNetEdgeCatalog(slices.Concat(groups.configMap, groups.pod))
		})
	}
}

// useNetEdgeMustGatherFixture serves handler as the only live target and keeps
// the default target-compatibility filtering. With mustGatherDirs it also
// enables openshift/mustgather over those archive directories.
func (s *ToolsetsSuite) useNetEdgeMustGatherFixture(handler http.Handler, mustGatherDirs ...string) {
	s.ResetHandlers()
	s.Handle(handler)
	s.Cfg = configuration.BaseDefault()
	s.Cfg.KubeConfig.SetForTest(s.KubeconfigFile(s.T()))
	test.ApplyEnvtestClientLimits(s.Cfg)
	enabled := append([]string(nil), s.Cfg.Toolsets.Get()...)
	enabled = append(enabled, (&netedgeToolset.Toolset{}).GetName())
	if len(mustGatherDirs) > 0 {
		quoted := make([]string, 0, len(mustGatherDirs))
		for _, dir := range mustGatherDirs {
			quoted = append(quoted, fmt.Sprintf("%q", dir))
		}
		configtest.OverlayTOML(s.T(), &s.Cfg, fmt.Sprintf("[toolset_configs.\"openshift/mustgather\"]\nmustgather_dirs = [%s]\n", strings.Join(quoted, ", ")))
		enabled = append(enabled, "openshift/mustgather")
	}
	s.Cfg.Toolsets.SetForTest(enabled)
	s.Require().True(s.Cfg.EnableTargetCompatibilityToolFilters.Get(), "target-compatibility filtering must be enabled by default")
	s.InitMcpClient()
}

func (s *ToolsetsSuite) TestNetEdgeMustGatherKeepsArchiveToolsWithoutLiveGVK() {
	groups := netEdgeTools((&netedgeToolset.Toolset{}).GetName())
	root, err := filepath.Abs(filepath.Join("..", "..", "evals", "testdata"))
	s.Require().NoError(err)
	first, second := filepath.Join(root, "must-gather"), filepath.Join(root, "must-gather-second")
	firstID, err := mg.ArchiveIDFromLocalPath(first)
	s.Require().NoError(err)
	routes := map[string][]string{"route.openshift.io/v1": {"Route"}}
	endpointSlices := map[string][]string{"discovery.k8s.io/v1": {"EndpointSlice"}}
	routesAndEndpointSlices := map[string][]string{"route.openshift.io/v1": {"Route"}, "discovery.k8s.io/v1": {"EndpointSlice"}}
	testCases := []struct {
		name             string
		coreKinds        []string
		groupVersions    map[string][]string
		tool             string
		args             map[string]any
		firstValue       string
		secondValue      string
		liveOnlyAbsent   []string
		mustGatherAbsent []string
	}{
		{
			name: "Route API group not served", coreKinds: []string{"Pod", "ConfigMap"}, groupVersions: endpointSlices,
			tool: "inspect_route", args: map[string]any{"namespace": "openshift-console", "route": "console"},
			firstValue: "console-openshift-console.apps.example.com", secondValue: "console-second.apps.example.com",
			liveOnlyAbsent: groups.route, mustGatherAbsent: []string{groups.route[0]},
		},
		{
			name: "ConfigMap missing from core v1", coreKinds: []string{"Pod"}, groupVersions: routesAndEndpointSlices,
			tool: "get_coredns_config", args: map[string]any{},
			firstValue: "prometheus :9153", secondValue: "forward . 192.0.2.53",
			liveOnlyAbsent: groups.configMap,
		},
		{
			name: "EndpointSlice API group not served", coreKinds: []string{"Pod", "ConfigMap"}, groupVersions: routes,
			tool: "get_service_endpoints", args: map[string]any{"namespace": "openshift-ingress", "service": "router-default"},
			firstValue: "10.128.0.5", secondValue: "10.129.0.9",
			liveOnlyAbsent: groups.endpointSlice,
		},
	}
	for _, tc := range testCases {
		archiveArgs := maps.Clone(tc.args)
		archiveArgs["archive_id"] = firstID
		s.Run(tc.name+" with must-gather enabled", func() {
			s.useNetEdgeMustGatherFixture(newNetEdgeDiscoveryFixture(tc.coreKinds, tc.groupVersions), first, second)
			s.requireNetEdgeCatalog(tc.mustGatherAbsent)

			result, err := s.CallTool(tc.tool, archiveArgs)
			s.Require().NoError(err)
			s.Require().False(result.IsError, "%s must read the selected archive: %v", tc.tool, result.Content)
			s.Require().Len(result.Content, 1)
			text := result.Content[0].(*mcp.TextContent).Text
			s.Contains(text, tc.firstValue)
			s.NotContains(text, tc.secondValue)

			emptyArgs := maps.Clone(tc.args)
			emptyArgs["archive_id"] = ""
			result, err = s.CallTool(tc.tool, emptyArgs)
			s.Require().NoError(err)
			s.Require().True(result.IsError)
			s.Contains(result.Content[0].(*mcp.TextContent).Text, "archive_id must not be empty")

			result, err = s.CallTool(tc.tool, tc.args)
			s.Require().NoError(err)
			s.True(result.IsError, "a live %s call must fail when the live cluster lacks its GVK", tc.tool)
			s.NotContains(result.Content[0].(*mcp.TextContent).Text, tc.firstValue, "a live %s call must not read the archive", tc.tool)
		})
		s.Run(tc.name+" with must-gather disabled", func() {
			s.useNetEdgeMustGatherFixture(newNetEdgeDiscoveryFixture(tc.coreKinds, tc.groupVersions))
			s.requireNetEdgeCatalog(tc.liveOnlyAbsent)

			_, err := s.CallTool(tc.tool, archiveArgs)
			s.ErrorContains(err, fmt.Sprintf("unknown tool %q", tc.tool))
		})
	}
	s.Run("Pod missing from core v1 with must-gather enabled", func() {
		s.useNetEdgeMustGatherFixture(newNetEdgeDiscoveryFixture([]string{"ConfigMap"}, routesAndEndpointSlices), first, second)
		s.requireNetEdgeCatalog(groups.pod)
	})
}
