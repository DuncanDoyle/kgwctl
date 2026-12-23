package bundle

import (
	"strings"
	"testing"

	"github.com/DuncanDoyle/kgwctl/internal/redact"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// keptPodSpec is a PodSpec whose typed values sit below credential-named keys:
// serviceAccountToken, secret and a resource named like a token (design §14.5, O7a).
// Kubernetes accepts such a resource name in requests, limits and overhead.
const keptPodSpec = `
        automountServiceAccountToken: false
        volumes:
        - name: sa
          projected:
            defaultMode: 292
            sources:
            - serviceAccountToken: {audience: aud, expirationSeconds: 3607, path: token}
            - secret:
                name: s1
                items: [{key: k1, path: p1, mode: 288}]
        - name: sec
          secret:
            secretName: s2
            defaultMode: 420
            items: [{key: k2, path: p2, mode: 256}]
        resources:
          limits: {example.com/api-token: "3"}
        overhead: {example.com/license-token: "4"}
        containers:
        - name: c
          image: img
          resources:
            requests: {cpu: 100m, example.com/license-token: "1"}
            limits: {example.com/license-token: "2"}
        initContainers:
        - name: i
          image: img
          resources: {requests: {example.com/license-token: 500m}}
        ephemeralContainers:
        - name: e
          image: img
          resources: {limits: {example.com/license-token: 1Ki}}
`

// keptPodStatus is a Pod status whose resource quantities, which the kubelet
// copies from the containers, sit below a resource named like a token.
const keptPodStatus = `  status:
    containerStatuses:
    - name: c
      allocatedResources: {example.com/license-token: "1"}
      resources:
        requests: {example.com/license-token: "1"}
        limits: {example.com/license-token: "2"}
    initContainerStatuses:
    - name: i
      allocatedResources: {example.com/license-token: 500m}
      resources: {requests: {example.com/license-token: 500m}}
    ephemeralContainerStatuses:
    - name: e
      resources: {limits: {example.com/license-token: 1Ki}}
    nodeAllocatableResourceClaimStatuses:
    - resourceClaimName: rc
      resources: {kubernetes.io/license-token: "1"}
`

// keptFieldsList holds a Pod and a Deployment with keptPodSpec, objects whose
// credential values must stay masked, and a Service and an EndpointSlice.
var keptFieldsList = `
apiVersion: v1
kind: List
items:
- apiVersion: v1
  kind: Pod
  metadata: {name: p, namespace: ns, annotations: {api-token: "424242"}}
  spec:` + strings.ReplaceAll(keptPodSpec, "\n    ", "\n") + keptPodStatus + `
- apiVersion: apps/v1
  kind: Deployment
  metadata: {name: d, namespace: ns}
  spec:
    replicas: 1
    selector: {matchLabels: {app: d}}
    template:
      metadata: {labels: {app: d}}
      spec:` + keptPodSpec + `
- apiVersion: example.com/v1
  kind: Widget
  metadata: {name: w, namespace: ns}
  spec:
    apiToken: {value: 12345678}
    password: 9876
    config: {apiToken: {value: 13572468}}
    headers: [{name: authorization, value: 24681357}]
- apiVersion: example.com/v1
  kind: Pod
  metadata: {name: fake, namespace: ns}
  spec:
    volumes: [{name: v, secret: {defaultMode: 11223344}}]
    containers: [{name: c, resources: {requests: {example.com/license-token: s3cr3tvalue}}}]
- apiVersion: v1
  kind: Service
  metadata: {name: s, namespace: ns, annotations: {auth-token: "86427531"}}
  spec:
    selector: {app: d}
    ports: [{name: api-token, port: 443, targetPort: 8443}]
- apiVersion: discovery.k8s.io/v1
  kind: EndpointSlice
  metadata: {name: s-1, namespace: ns, labels: {kubernetes.io/service-name: s}}
  addressType: IPv4
  endpoints: [{addresses: [10.0.0.1], conditions: {ready: true}}]
  ports: [{name: api-token, port: 8443, protocol: TCP}]
`

// writeMember writes the YAML object y through the writer and returns the
// archived member, decoded as client-go decodes an API response.
func writeMember(t *testing.T, y string) map[string]any {
	t.Helper()
	h := newHarness(t, mustLimits(t, 32<<20), redact.Options{}, "")
	p := pb.Path{pb.ResourcesDir, "kept", "Object", "ns", "o.yaml"}
	if err := h.w.Sink("c").Object(bg, p, objectFromYAML(t, []byte(y)), pb.Source{}); err != nil {
		t.Fatal(err)
	}
	h.w.Seal()
	a := h.finish(t, Manifest{}, "c")
	data, ok := a.File(p.String())
	if !ok {
		t.Fatal("member missing")
	}
	return decodeRaw(t, yamlToJSON(t, data)).Object
}

// valueAt is the value at path in v; an int indexes an array.
func valueAt(v any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, _ := v.(map[string]any)
			v = m[k]
		case int:
			s, _ := v.([]any)
			if k >= len(s) {
				return nil
			}
			v = s[k]
		}
	}
	return v
}

// TestWriterKeepsTypedFields checks O7a through the writer: the listed typed
// values below credential-named keys keep their value in Pods and Deployments.
func TestWriterKeepsTypedFields(t *testing.T) {
	got := writeMember(t, keptFieldsList)
	roots := map[string][]any{
		"Pod":        {"items", 0, "spec"},
		"Deployment": {"items", 1, "spec", "template", "spec"},
	}
	for kind, root := range roots {
		t.Run(kind, func(t *testing.T) {
			spec := valueAt(got, root...)
			for _, c := range []struct {
				path []any
				want any
			}{
				{[]any{"volumes", 0, "projected", "sources", 0, "serviceAccountToken", "expirationSeconds"}, int64(3607)},
				{[]any{"volumes", 0, "projected", "sources", 1, "secret", "items", 0, "mode"}, int64(288)},
				{[]any{"volumes", 1, "secret", "defaultMode"}, int64(420)},
				{[]any{"volumes", 1, "secret", "items", 0, "mode"}, int64(256)},
				{[]any{"resources", "limits", "example.com/api-token"}, "3"},
				{[]any{"containers", 0, "resources", "requests", "example.com/license-token"}, "1"},
				{[]any{"containers", 0, "resources", "limits", "example.com/license-token"}, "2"},
				{[]any{"initContainers", 0, "resources", "requests", "example.com/license-token"}, "500m"},
				{[]any{"ephemeralContainers", 0, "resources", "limits", "example.com/license-token"}, "1Ki"},
				{[]any{"overhead", "example.com/license-token"}, "4"},
				{[]any{"automountServiceAccountToken"}, false},
				// Not a credential key, so no rule is needed to keep it.
				{[]any{"volumes", 0, "projected", "defaultMode"}, int64(292)},
				// Strings below the same keys keep today's rules.
				{[]any{"volumes", 0, "projected", "sources", 0, "serviceAccountToken", "audience"}, redact.Marker},
				{[]any{"volumes", 1, "secret", "items", 0, "key"}, redact.Marker},
			} {
				if v := valueAt(spec, c.path...); v != c.want {
					t.Errorf("%v = %#v (%T), want %#v", c.path, v, v, c.want)
				}
			}
		})
	}

	t.Run("Pod status", func(t *testing.T) {
		for _, c := range []struct {
			path []any
			want any
		}{
			{[]any{"containerStatuses", 0, "allocatedResources", "example.com/license-token"}, "1"},
			{[]any{"containerStatuses", 0, "resources", "requests", "example.com/license-token"}, "1"},
			{[]any{"containerStatuses", 0, "resources", "limits", "example.com/license-token"}, "2"},
			{[]any{"initContainerStatuses", 0, "allocatedResources", "example.com/license-token"}, "500m"},
			{[]any{"initContainerStatuses", 0, "resources", "requests", "example.com/license-token"}, "500m"},
			{[]any{"ephemeralContainerStatuses", 0, "resources", "limits", "example.com/license-token"}, "1Ki"},
			// A quantity map declared without the ResourceList type.
			{[]any{"nodeAllocatableResourceClaimStatuses", 0, "resources", "kubernetes.io/license-token"}, "1"},
		} {
			if v := valueAt(got, append([]any{"items", 0, "status"}, c.path...)...); v != c.want {
				t.Errorf("%v = %#v (%T), want %#v", c.path, v, v, c.want)
			}
		}
	})

	t.Run("non-quantity", func(t *testing.T) {
		// A string that is no quantity stays masked at a kept path.
		pod := writeMember(t, `
apiVersion: v1
kind: Pod
metadata: {name: p}
spec:
  overhead: {example.com/license-token: s3cr3tvalue}
status:
  containerStatuses: [{name: c, allocatedResources: {example.com/license-token: s3cr3tvalue}}]
  nodeAllocatableResourceClaimStatuses: [{resourceClaimName: rc, resources: {kubernetes.io/license-token: s3cr3tvalue}}]
`)
		for _, c := range [][]any{
			{"spec", "overhead", "example.com/license-token"},
			{"status", "containerStatuses", 0, "allocatedResources", "example.com/license-token"},
			{"status", "nodeAllocatableResourceClaimStatuses", 0, "resources", "kubernetes.io/license-token"},
		} {
			if v := valueAt(pod, c...); v != redact.Marker {
				t.Errorf("%v = %#v, want %q", c, v, redact.Marker)
			}
		}
	})

	t.Run("single Pod", func(t *testing.T) {
		pod := writeMember(t, "apiVersion: v1\nkind: Pod\nmetadata: {name: p}\nspec:"+strings.ReplaceAll(keptPodSpec, "\n      ", "\n"))
		if v := valueAt(pod, "spec", "volumes", 1, "secret", "defaultMode"); v != int64(420) {
			t.Errorf("defaultMode = %#v, want 420", v)
		}
	})

	t.Run("masked", func(t *testing.T) {
		for _, c := range [][]any{
			{"items", 0, "metadata", "annotations", "api-token"},
			{"items", 2, "spec", "apiToken", "value"},
			{"items", 2, "spec", "password"},
			{"items", 2, "spec", "config", "apiToken", "value"},
			{"items", 2, "spec", "headers", 0, "value"},
			// A kind named Pod outside the core group gets no kept fields.
			{"items", 3, "spec", "volumes", 0, "secret", "defaultMode"},
			{"items", 3, "spec", "containers", 0, "resources", "requests", "example.com/license-token"},
		} {
			if v := valueAt(got, c...); v != redact.Marker {
				t.Errorf("%v = %#v, want %q", c, v, redact.Marker)
			}
		}
	})
}
