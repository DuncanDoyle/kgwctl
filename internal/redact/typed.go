package redact

import (
	"reflect"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// keptTypedField is a path from an object's root whose value stays even below
// a credential-named key. "[]" is an array element and "*" any one map key. A
// quantity value may be a string that parses as a resource.Quantity; any
// other value stays only as a number.
type keptTypedField struct {
	path     []string
	quantity bool
}

// keptPodSpecFields are the reviewed non-quantity fields of design §14.5
// (O7a), relative to a PodSpec. Each must be a field that cannot hold a secret.
var keptPodSpecFields = []string{
	"volumes.[].projected.sources.[].serviceAccountToken.expirationSeconds",
	"volumes.[].projected.sources.[].secret.items.[].mode",
	"volumes.[].secret.defaultMode",
	"volumes.[].secret.items.[].mode",
}

// keptTypedPaths are the kept fields per apiVersion and kind. The quantity
// paths come from k8s.io/api, so no quantity field is missed or goes stale.
var keptTypedPaths = map[string][]keptTypedField{
	"v1/Pod":             keptFields("spec.", "", reflect.TypeFor[corev1.Pod]()),
	"apps/v1/Deployment": keptFields("spec.template.spec.", "spec.template.", reflect.TypeFor[corev1.PodTemplateSpec]()),
}

// keptFields joins keptPodSpecFields below specPrefix with the quantity
// paths of t below typePrefix.
func keptFields(specPrefix, typePrefix string, t reflect.Type) []keptTypedField {
	var fs []keptTypedField
	for _, p := range keptPodSpecFields {
		fs = append(fs, keptTypedField{strings.Split(specPrefix+p, "."), false})
	}
	for _, p := range quantityPaths(t, nil, nil) {
		fs = append(fs, keptTypedField{strings.Split(typePrefix+strings.Join(p, "."), "."), true})
	}
	return fs
}

var quantityType = reflect.TypeFor[resource.Quantity]()

// quantityPaths returns the JSON path of every resource.Quantity value in t,
// also as a map or slice element whatever the map's named type; seen guards
// against recursive types.
func quantityPaths(t reflect.Type, at []string, seen []reflect.Type) [][]string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == quantityType {
		return [][]string{at}
	}
	switch t.Kind() {
	case reflect.Slice, reflect.Array:
		return quantityPaths(t.Elem(), slices.Concat(at, []string{"[]"}), seen)
	case reflect.Map:
		return quantityPaths(t.Elem(), slices.Concat(at, []string{"*"}), seen)
	case reflect.Struct:
	default:
		return nil
	}
	if slices.Contains(seen, t) {
		return nil
	}
	seen = slices.Concat(seen, []reflect.Type{t})
	var out [][]string
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		switch {
		case name == "-":
			continue
		case f.Anonymous && name == "", strings.Contains(opts, "inline"):
			out = append(out, quantityPaths(f.Type, at, seen)...)
			continue
		case name == "":
			name = f.Name
		}
		out = append(out, quantityPaths(f.Type, slices.Concat(at, []string{name}), seen)...)
	}
	return out
}

// keptTyped reports whether v, at the walker's current trail, is a value of
// keptTypedPaths for the object's kind.
func (w *walker) keptTyped(v *node) bool {
	if w.mode != modeObject {
		return false
	}
	rel := w.trail[w.base:]
	for _, f := range keptTypedPaths[w.apiVersion+"/"+w.kind] {
		if !matchPath(f.path, rel) {
			continue
		}
		switch v.kind {
		case kindLiteral:
			lit := string(v.lit)
			return lit != "null" && lit != "true" && lit != "false"
		case kindString:
			_, err := resource.ParseQuantity(v.str)
			return f.quantity && err == nil
		}
		return false
	}
	return false
}

// matchPath reports whether trail matches pattern, where "*" matches one map key.
func matchPath(pattern, trail []string) bool {
	if len(pattern) != len(trail) {
		return false
	}
	for i, p := range pattern {
		if p != trail[i] && (p != "*" || trail[i] == "[]") {
			return false
		}
	}
	return true
}
