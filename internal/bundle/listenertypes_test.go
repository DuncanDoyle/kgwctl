package bundle

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DuncanDoyle/xdsview/pkg/envoy/model"
	"github.com/DuncanDoyle/xdsview/pkg/envoy/parser"

	"github.com/DuncanDoyle/kgwctl/internal/redact"
	pb "github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

const listenersType = "type.googleapis.com/envoy.admin.v3.ListenersConfigDump"

// jsonType is the JSON type of a decoded value.
func jsonType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case json.Number, float64:
		return "number"
	case bool:
		return "bool"
	}
	return fmt.Sprintf("%T", v)
}

// listenerFields maps the location of every field the listener decode reads
// (xdsview parser: names, state objects, error_state and the listener in its
// failed_configuration, addresses, filter chain and filter names) to its JSON
// type. Absent fields are left out.
func listenerFields(doc any) map[string]string {
	out := map[string]string{}
	at := func(m map[string]any, loc string, keys ...string) {
		for _, k := range keys {
			if v, ok := m[k]; ok {
				out[loc+"."+k] = jsonType(v)
			}
		}
	}
	obj := func(v any) map[string]any { m, _ := v.(map[string]any); return m }
	arr := func(v any) []any { a, _ := v.([]any); return a }
	body := func(b map[string]any, loc string) {
		at(b, loc, "name", "address", "filter_chains", "default_filter_chain", "metadata")
		if a := obj(b["address"]); a != nil {
			at(a, loc+".address", "socket_address")
			at(obj(a["socket_address"]), loc+".address.socket_address", "address", "port_value")
		}
		for i, fc := range arr(b["filter_chains"]) {
			floc := fmt.Sprintf("%s.filter_chains[%d]", loc, i)
			at(obj(fc), floc, "name", "filters")
			for j, f := range arr(obj(fc)["filters"]) {
				at(obj(f), fmt.Sprintf("%s.filters[%d]", floc, j), "name", "typed_config")
			}
		}
	}
	for i, c := range arr(obj(doc)["configs"]) {
		sec := obj(c)
		if sec["@type"] != listenersType {
			continue
		}
		loc := fmt.Sprintf("configs[%d]", i)
		at(sec, loc, "@type", "static_listeners", "dynamic_listeners")
		for j, e := range arr(sec["static_listeners"]) {
			eloc := fmt.Sprintf("%s.static_listeners[%d]", loc, j)
			at(obj(e), eloc, "last_updated", "listener")
			body(obj(obj(e)["listener"]), eloc+".listener")
		}
		for j, e := range arr(sec["dynamic_listeners"]) {
			eloc := fmt.Sprintf("%s.dynamic_listeners[%d]", loc, j)
			at(obj(e), eloc, "name", "active_state", "warming_state", "draining_state", "error_state")
			es := obj(obj(e)["error_state"])
			at(es, eloc+".error_state", "details", "last_update_attempt", "failed_configuration")
			body(obj(es["failed_configuration"]), eloc+".error_state.failed_configuration")
			for _, st := range []string{"active_state", "warming_state", "draining_state"} {
				s := obj(obj(e)[st])
				at(s, eloc+"."+st, "last_updated", "listener")
				body(obj(s["listener"]), eloc+"."+st+".listener")
			}
		}
	}
	return out
}

func decodeNumbers(t *testing.T, b []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// withErrorStates returns dump with a rejected listener whose error_state
// details carry a token, an LDS-wide error, and a listener whose filter chain
// holds an inline private key, all in its listeners section.
func withErrorStates(t *testing.T, dump []byte) []byte {
	t.Helper()
	doc := decodeNumbers(t, dump).(map[string]any)
	for _, c := range doc["configs"].([]any) {
		sec := c.(map[string]any)
		if sec["@type"] != listenersType {
			continue
		}
		dl, _ := sec["dynamic_listeners"].([]any)
		sec["dynamic_listeners"] = append(dl,
			map[string]any{"name": "listener~8443", "error_state": map[string]any{
				"details":             "Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJjYW5hcnkifQ.c2lnbmF0dXJlY2FuYXJ5",
				"last_update_attempt": "2026-11-21T10:00:00Z",
				"failed_configuration": map[string]any{"@type": "type.googleapis.com/envoy.config.listener.v3.Listener",
					"name": "listener~8443", "address": map[string]any{"socket_address": map[string]any{"address": "0.0.0.0", "port_value": json.Number("8443")}}},
			}},
			map[string]any{"error_state": map[string]any{"details": "LDS update rejected", "last_update_attempt": "2026-11-21T10:00:01Z"}},
			map[string]any{"name": "listener~9443", "active_state": map[string]any{"last_updated": "2026-11-21T10:00:02Z",
				"listener": map[string]any{"name": "listener~9443",
					"address": map[string]any{"socket_address": map[string]any{"address": "0.0.0.0", "port_value": json.Number("9443")}},
					"filter_chains": []any{map[string]any{"name": "tls", "transport_socket": map[string]any{"typed_config": map[string]any{
						"common_tls_context": map[string]any{"tls_certificates": []any{map[string]any{
							"private_key": map[string]any{"inline_string": "-----BEGIN PRIVATE KEY-----\nkeycanary\n-----END PRIVATE KEY-----"}}}}}}}}}}},
		)
		b, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	t.Fatal("no listeners section")
	return nil
}

// listenerSummary is what the listener decode makes of a dump.
func listenerSummary(t *testing.T, b []byte) ([]string, int) {
	t.Helper()
	snap, err := parser.Parse(bytes.NewReader(b), parser.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range snap.Listeners {
		out = append(out, fmt.Sprintf("%s %s %s error=%t", l.Name, l.Address, l.State.Status, l.State.Error != nil))
	}
	skipped := 0
	for _, w := range snap.Warnings {
		if w.Code == model.WarnSectionSkipped {
			skipped++
		}
	}
	return out, skipped
}

// TestConfigDumpKeepsListenerTypes: the config dump writer's redaction keeps
// the JSON type of every field the listener decode reads, over the recorded
// dumps and a variant with error states and an inline key (design §6.4). The
// decode sees the same listeners, and credential fields are still redacted.
func TestConfigDumpKeepsListenerTypes(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "testdata", "dumps", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no recorded dumps: %v", err)
	}
	type input struct {
		name string
		body []byte
	}
	var inputs []input
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, input{filepath.Base(f), b})
	}
	demo, _ := os.ReadFile(filepath.Join("..", "..", "testdata", "dumps", "demo.json"))
	inputs = append(inputs, input{"demo-error-states", withErrorStates(t, demo)})

	h := newHarness(t, mustLimits(t, 512<<20), redact.Options{}, "")
	s := h.w.Sink("c")
	for i, in := range inputs {
		p := pb.Path{pb.ProxiesDir, "ns", fmt.Sprintf("pod-%d", i), pb.ConfigDumpFile}
		if err := s.JSON(bg, JSONConfigDump, p, bytes.NewReader(in.body), pb.Source{}); err != nil {
			t.Fatalf("%s: %v", in.name, err)
		}
	}
	h.w.Seal()
	a := h.finish(t, Manifest{}, "c")

	seen := map[string]bool{}
	for i, in := range inputs {
		t.Run(in.name, func(t *testing.T) {
			out, ok := a.File(fmt.Sprintf("proxies/ns/pod-%d/config_dump.json", i))
			if !ok {
				t.Fatal("dump not written")
			}
			want, got := listenerFields(decodeNumbers(t, in.body)), listenerFields(decodeNumbers(t, out))
			if !maps.Equal(got, want) {
				for k, v := range want {
					if got[k] != v {
						t.Errorf("%s: %s after redaction, %s before", k, got[k], v)
					}
				}
			}
			for k, v := range want {
				seen[k[strings.LastIndex(k, ".")+1:]+" "+v] = true
				if strings.Contains(k, ".failed_configuration.") {
					seen["failed_configuration "+k[strings.LastIndex(k, ".")+1:]+" "+v] = true
				}
			}
			wantL, wantSkipped := listenerSummary(t, in.body)
			gotL, gotSkipped := listenerSummary(t, out)
			if !slices.Equal(gotL, wantL) || gotSkipped != wantSkipped {
				t.Errorf("decoded listeners %v (%d skipped), want %v (%d skipped)", gotL, gotSkipped, wantL, wantSkipped)
			}
			for _, canary := range []string{"keycanary", "c2lnbmF0dXJlY2FuYXJ5"} {
				if bytes.Contains(out, []byte(canary)) {
					t.Errorf("redacted dump holds %q", canary)
				}
			}
		})
	}
	// The fields the test guards were present, so it can't pass on empty input.
	for _, f := range []string{"port_value number", "address string", "error_state object", "active_state object",
		"details string", "name string", "static_listeners array", "dynamic_listeners array",
		"failed_configuration name string", "failed_configuration port_value number"} {
		if !seen[f] {
			t.Errorf("no input had %s", f)
		}
	}
	if c := listenerFields(map[string]any{"configs": []any{map[string]any{"@type": listenersType,
		"static_listeners": []any{map[string]any{"listener": map[string]any{"address": map[string]any{
			"socket_address": map[string]any{"port_value": "[redacted]"}}}}}}}}); c["configs[0].static_listeners[0].listener.address.socket_address.port_value"] != "string" {
		t.Errorf("the comparison misses a number turned string: %v", c)
	}
}
