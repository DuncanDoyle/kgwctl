package bundle

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/DuncanDoyle/kgwctl/internal/bundle/bundletest"
	"github.com/DuncanDoyle/kgwctl/internal/redact"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// fidelityCase is an object outside the canary corpus that §14.9 names.
type fidelityCase struct {
	yaml string
	// canaries must appear nowhere in the archive.
	canaries []string
	// kept are values the member must hold, as paths from its root.
	kept []keptValue
}

type keptValue struct {
	path []any
	want any
}

// fidelityExtra are the objects outside the canary corpus.
var fidelityExtra = map[string]fidelityCase{
	"credential-booleans": {yaml: `
apiVersion: v1
kind: List
items:
- apiVersion: apps/v1
  kind: Deployment
  metadata: {name: kgw, namespace: ns, labels: {app: kgw, api-token: abc}}
  spec:
    replicas: 2
    template:
      spec: {automountServiceAccountToken: false, containers: [{name: c, image: img}]}
- apiVersion: v1
  kind: ServiceAccount
  metadata: {name: kgw, namespace: ns}
  automountServiceAccountToken: true
- apiVersion: example.com/v1
  kind: Widget
  metadata: {name: w, namespace: ns}
  spec:
    password: 123456
    ratio: 1.5
    auth: {token: false, enabled: true}
    headers: [{name: x-api-key, value: true}, {name: x-trace, value: false}]
`,
		canaries: []string{"123456"},
		kept: []keptValue{
			{[]any{"items", 0, "spec", "template", "spec", "automountServiceAccountToken"}, false},
			{[]any{"items", 1, "automountServiceAccountToken"}, true},
		},
	},
	"kept-typed-fields": {
		yaml:     keptFieldsList,
		canaries: []string{"424242", "12345678", "13572468", "24681357", "11223344", "s3cr3tvalue", "86427531"},
		kept: []keptValue{
			{[]any{"items", 0, "spec", "volumes", 0, "projected", "sources", 0, "serviceAccountToken", "expirationSeconds"}, int64(3607)},
			{[]any{"items", 0, "spec", "volumes", 1, "secret", "defaultMode"}, int64(420)},
			{[]any{"items", 0, "spec", "volumes", 1, "secret", "items", 0, "mode"}, int64(256)},
			{[]any{"items", 0, "spec", "containers", 0, "resources", "requests", "example.com/license-token"}, "1"},
			{[]any{"items", 1, "spec", "template", "spec", "volumes", 0, "projected", "sources", 0, "serviceAccountToken", "expirationSeconds"}, int64(3607)},
			{[]any{"items", 1, "spec", "template", "spec", "volumes", 0, "projected", "sources", 1, "secret", "items", 0, "mode"}, int64(288)},
			{[]any{"items", 1, "spec", "template", "spec", "resources", "limits", "example.com/api-token"}, "3"},
			{[]any{"items", 0, "spec", "overhead", "example.com/license-token"}, "4"},
			{[]any{"items", 1, "spec", "template", "spec", "overhead", "example.com/license-token"}, "4"},
			{[]any{"items", 0, "status", "containerStatuses", 0, "allocatedResources", "example.com/license-token"}, "1"},
			{[]any{"items", 0, "status", "nodeAllocatableResourceClaimStatuses", 0, "resources", "kubernetes.io/license-token"}, "1"},
			{[]any{"items", 0, "status", "containerStatuses", 0, "resources", "limits", "example.com/license-token"}, "2"},
			{[]any{"items", 0, "status", "initContainerStatuses", 0, "allocatedResources", "example.com/license-token"}, "500m"},
		},
	},
}

// TestWriterFidelity is the writer fidelity test of design §14.9. Each object
// goes from raw API JSON through client-go's decoding and the writer. The
// archive is checked on its own: canaries are gone, kept values survive, and
// every Pod, Deployment, Namespace, Service and EndpointSlice passes
// Snellius's typed check. The member also equals the redactor's output, which
// differs from the API object only at values a rule rewrote or at the two
// documented removals.
func TestWriterFidelity(t *testing.T) {
	type input struct {
		name     string
		raw      []byte
		headers  []string
		canaries []string
		keep     []string
		kept     []keptValue
	}
	var inputs []input
	for _, fx := range bundletest.Corpus(t) {
		if fx.Method != bundletest.MethodObject || fx.ExpectError != "" {
			continue
		}
		inputs = append(inputs, input{fx.Dir + "/" + fx.Name, yamlToJSON(t, fx.Input), fx.ExtraHeaders, fx.Canaries, fx.Keep, nil})
	}
	for name, c := range fidelityExtra {
		inputs = append(inputs, input{name, yamlToJSON(t, []byte(c.yaml)), nil, c.canaries, nil, c.kept})
	}
	if len(inputs) < 15 {
		t.Fatalf("%d object inputs", len(inputs))
	}
	typed := map[string]int{}
	for _, in := range inputs {
		t.Run(in.name, func(t *testing.T) {
			ro := redact.Options{ExtraHeaders: in.headers}
			// client-go's dynamic client decodes a response with the unstructured JSON scheme.
			api := decodeRaw(t, in.raw)

			red := api.DeepCopy()
			fs, err := redact.Object(red, ro)
			if err != nil {
				t.Fatal(err)
			}
			want := roundTrip(t, red.Object)

			h := newHarness(t, mustLimits(t, 32<<20), ro, "")
			p := pb.Path{pb.ResourcesDir, "fidelity", "Object", "ns", "o.yaml"}
			if err := h.w.Sink("c").Object(bg, p, api.DeepCopy(), pb.Source{}); err != nil {
				t.Fatal(err)
			}
			h.w.Seal()
			a := h.finish(t, Manifest{}, "c")
			data, ok := a.File(p.String())
			if !ok {
				t.Fatal("member missing")
			}
			got := decodeRaw(t, yamlToJSON(t, data)).Object

			// Checks on the archive alone, independent of the redactor's output.
			for _, m := range a.Members {
				for _, c := range in.canaries {
					if bytes.Contains(m.Data, []byte(c)) {
						t.Errorf("canary %q in %s", c, m.Name)
					}
				}
			}
			for _, k := range in.keep {
				if !bytes.Contains(data, []byte(k)) {
					t.Errorf("kept value %q missing", k)
				}
			}
			for _, k := range in.kept {
				if v := valueAt(got, k.path...); v != k.want {
					t.Errorf("%v = %#v, want %#v", k.path, v, k.want)
				}
			}
			objs := []any{got}
			if items, ok := got["items"].([]any); ok {
				objs = items
			}
			for _, o := range objs {
				m, _ := o.(map[string]any)
				ok, checked := typedIdentity(m)
				if !checked {
					continue
				}
				typed[m["kind"].(string)]++
				if !ok {
					t.Errorf("%s %v fails the typed check: %v", m["kind"], valueAt(m, "metadata", "name"), m)
				}
			}

			if !reflect.DeepEqual(got, want) {
				t.Fatalf("member differs from the redactor's output:\nmember: %v\nredactor: %v", got, want)
			}
			pair := slices.ContainsFunc(fs, func(f redact.Finding) bool { return f.Rule == redact.RuleHeaderPair })
			for _, d := range fidelityDiff(roundTrip(t, api.Object), want, nil, pair) {
				t.Error(d)
			}
		})
	}
	for _, k := range []string{"Pod", "Deployment", "Service", "EndpointSlice"} {
		if typed[k] == 0 {
			t.Errorf("no %s passed through the typed check", k)
		}
	}
}

func yamlToJSON(t *testing.T, y []byte) []byte {
	t.Helper()
	j, err := yaml.YAMLToJSON(y)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func decodeRaw(t *testing.T, raw []byte) *unstructured.Unstructured {
	t.Helper()
	u := &unstructured.Unstructured{}
	if err := u.UnmarshalJSON(raw); err != nil {
		t.Fatal(err)
	}
	return u
}

// roundTrip is obj after a JSON encode and the same decode (§14.8).
func roundTrip(t *testing.T, obj map[string]any) map[string]any {
	t.Helper()
	b, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return decodeRaw(t, b).Object
}

// fidelityDiff lists the differences between the API object api and the
// redacted red that no rule explains. pair says a header-pair rule fired.
func fidelityDiff(api, red any, path []string, pair bool) []string {
	at := strings.Join(path, ".")
	switch a := api.(type) {
	case map[string]any:
		r, ok := red.(map[string]any)
		if !ok {
			return []string{fmt.Sprintf("%s: object became %T", at, red)}
		}
		var out []string
		for k, av := range a {
			rv, ok := r[k]
			if !ok {
				if !removed(path, k) {
					out = append(out, fmt.Sprintf("%s: key %q removed", at, k))
				}
				continue
			}
			out = append(out, fidelityDiff(av, rv, append(slices.Clone(path), k), pair)...)
		}
		for k := range r {
			if _, ok := a[k]; !ok {
				out = append(out, fmt.Sprintf("%s: key %q added", at, k))
			}
		}
		return out
	case []any:
		r, ok := red.([]any)
		if !ok || len(r) != len(a) {
			return []string{fmt.Sprintf("%s: array became %v", at, red)}
		}
		var out []string
		for i := range a {
			out = append(out, fidelityDiff(a[i], r[i], append(slices.Clone(path), "[]"), pair)...)
		}
		return out
	}
	if reflect.DeepEqual(api, red) {
		return nil
	}
	rs, _ := red.(string)
	switch api.(type) {
	case string:
		jwks := len(path) >= 3 && slices.Equal(path[len(path)-3:], []string{"jwks", "local", "inline"})
		if strings.Contains(rs, redact.Marker) || jwks {
			return nil
		}
	case int64, float64:
		if rs == redact.Marker {
			return nil
		}
	case bool:
		// Only a sensitive pair's value masks a boolean.
		if rs == redact.Marker && pair && path[len(path)-1] == "value" {
			return nil
		}
	}
	return []string{fmt.Sprintf("%s: %v (%T) became %v (%T)", at, api, api, red, red)}
}

// removed reports whether key k of the object at path is one of the two
// documented removals; path is relative to an object or a List item.
func removed(path []string, k string) bool {
	if i := slices.Index(path, "[]"); i >= 0 && len(path) > 0 && path[0] == "items" {
		path = path[i+1:]
	}
	switch {
	case k == "managedFields":
		return slices.Equal(path, []string{"metadata"})
	case k == "kubectl.kubernetes.io/last-applied-configuration":
		return slices.Equal(path, []string{"metadata", "annotations"})
	}
	return false
}
