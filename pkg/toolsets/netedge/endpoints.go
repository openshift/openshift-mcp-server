package netedge

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	mg "github.com/containers/kubernetes-mcp-server/pkg/ocp/mustgather"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets/core"
	"github.com/google/jsonschema-go/jsonschema"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/yaml"
)

var serviceEndpointSliceGVK = schema.GroupVersionKind{
	Group:   "discovery.k8s.io",
	Version: "v1",
	Kind:    "EndpointSlice",
}

func initEndpoints(ctx context.Context, inspector api.ClusterInspector, cfg *config.Config) []api.ServerTool {
	properties := core.PageProperties(map[string]*jsonschema.Schema{
		"namespace": {Type: "string", Description: "Service namespace"},
		"service":   {Type: "string", Description: "Service name"},
	})
	description := "Return EndpointSlice objects for a Service to verify backend pod availability."
	if offlineEnabled(cfg) {
		description += " Use limit and continue to page through live results."
		// Copy the shared schemas before adding archive-specific descriptions.
		limit := *properties["limit"]
		limit.Description = "Maximum number of EndpointSlices to return. Omit or set to 0 to request all matches. With archive_id, this caps a single response."
		properties["limit"] = &limit
		continuation := *properties["continue"]
		continuation.Description += " Only supported for live cluster calls."
		properties["continue"] = &continuation
	} else {
		description += core.ListPageSentence
	}
	return withOfflineSupport([]api.ServerTool{
		{
			Tool: api.Tool{
				Name:        "get_service_endpoints",
				Description: description,
				InputSchema: &jsonschema.Schema{
					Type:       "object",
					Properties: properties,
					Required:   []string{"namespace", "service"},
				},
				Annotations: api.ToolAnnotations{
					Title:           "Get Service Endpoints",
					ReadOnlyHint:    ptr.To(true),
					DestructiveHint: ptr.To(false),
					OpenWorldHint:   ptr.To(true),
				},
			},
			RBAC: api.RBACBounded(api.RBACRequirement{
				Verbs: []string{"list"},
				Target: api.RBACTarget{Resource: &api.RBACResourceTarget{
					APIGroup: "discovery.k8s.io",
					Resource: "endpointslices",
				}},
				Namespace: &api.RBACNamespace{Argument: "namespace"},
			}),
			Handler:                    getServiceEndpoints,
			TargetCompatibilityFilters: []api.TargetCompatibilityFilter{targetHasGVK(inspector, serviceEndpointSliceGVK)},
		},
	}, cfg)
}

func getServiceEndpoints(params api.ToolHandlerParams) (*api.ToolCallResult, error) {
	namespace, err := api.RequiredString(params, "namespace")
	if err != nil {
		return api.NewToolCallResult("", err), nil
	}
	serviceName, err := api.RequiredString(params, "service")
	if err != nil {
		return api.NewToolCallResult("", err), nil
	}

	gvr := schema.GroupVersionResource{
		Group:    "discovery.k8s.io",
		Version:  "v1",
		Resource: "endpointslices",
	}

	// EndpointSlices are linked to a service via the "kubernetes.io/service-name" label
	opts := metav1.ListOptions{LabelSelector: "kubernetes.io/service-name=" + serviceName}
	if err := core.ApplyListPage(api.WrapParams(params), &opts); err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to list EndpointSlices for service %s/%s: %w", namespace, serviceName, err)), nil
	}

	p, offline, err := selectedArchive(params)
	if err != nil {
		return api.NewToolCallResult("", err), nil
	}
	var list *unstructured.UnstructuredList
	if offline {
		if opts.Continue != "" {
			return api.NewToolCallResult("", errors.New("continue is only supported for live cluster calls. Omit it when using archive_id")), nil
		}
		gvk := schema.GroupVersionKind{Group: "discovery.k8s.io", Version: "v1", Kind: "EndpointSlice"}
		list, err = p.ListResources(params.Context, gvk, namespace, mg.ListOptions{
			LabelSelector: opts.LabelSelector,
			Limit:         int(min(opts.Limit, math.MaxInt)),
		})
		if err != nil {
			return api.NewToolCallResult("", fmt.Errorf("failed to list EndpointSlices for service %s/%s from must-gather: %w", namespace, serviceName, err)), nil
		}
	} else {
		list, err = params.DynamicClient().Resource(gvr).Namespace(namespace).List(params.Context, opts)
		if err != nil {
			return api.NewToolCallResult("", fmt.Errorf("failed to list EndpointSlices for service %s/%s: %w", namespace, serviceName, core.ListErr(err))), nil
		}
	}

	items := list.Items
	truncated := offline && mg.ListTruncated(list)
	if len(items) == 0 {
		if truncated {
			message := api.LimitString(params.Context, "no EndpointSlices fit within the must-gather result limit")
			return api.NewToolCallResult("", errors.New(message)), nil
		}
		return api.NewToolCallResult("", fmt.Errorf("no EndpointSlices found for service %s/%s", namespace, serviceName)), nil
	}

	// Extract KeyFields from EndpointSlices
	var keyFields []map[string]interface{}
	for _, eps := range items {
		kf := map[string]interface{}{
			"Name":      eps.GetName(),
			"Namespace": eps.GetNamespace(),
		}

		if endpoints, found, err := unstructured.NestedSlice(eps.Object, "endpoints"); found && err == nil {
			var addresses []string
			var nodeNames []string
			for _, epRaw := range endpoints {
				if ep, ok := epRaw.(map[string]interface{}); ok {
					if addrs, ok := ep["addresses"].([]interface{}); ok {
						for _, a := range addrs {
							if addrStr, ok := a.(string); ok {
								addresses = append(addresses, addrStr)
							}
						}
					}
					if nodeName, ok := ep["nodeName"].(string); ok {
						nodeNames = append(nodeNames, nodeName)
					}
				}
			}
			kf["Addresses"] = addresses
			kf["NodeNames"] = nodeNames
		}

		if ports, found, err := unstructured.NestedSlice(eps.Object, "ports"); found && err == nil {
			kf["Ports"] = ports
		}

		keyFields = append(keyFields, kf)
	}

	resultObj := map[string]interface{}{
		"KeyFields":         keyFields,
		"RawEndpointSlices": items,
	}

	data, err := yaml.Marshal(resultObj)
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to marshal endpoint slices as yaml: %w", err)), nil
	}

	text := string(data)
	if truncated {
		text = "# Partial EndpointSlice results from must-gather due to a size limit.\n" + text
	}
	text = api.LimitString(params.Context, text)
	if list.GetContinue() == "" {
		return api.NewToolCallResult(text, nil), nil
	}
	paged, structured := core.WithListPage(text, resultObj, list)
	return api.NewToolCallResultFull(paged, structured, nil), nil
}
