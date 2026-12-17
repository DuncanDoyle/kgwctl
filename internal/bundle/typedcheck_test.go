package bundle

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// This file mirrors Snellius v0.10.0's typed check (pkg/offline/assemble.go,
// typedIdentity), which is unexported. Keep it in step when Snellius changes it.

// typedFor is a new typed object for the kinds Snellius converts; nil for any other.
func typedFor(apiVersion, kind string) any {
	gv, err := schema.ParseGroupVersion(apiVersion)
	if err != nil {
		return nil
	}
	switch gv.Group + "/" + kind {
	case "apps/Deployment":
		return &appsv1.Deployment{}
	case "/Pod":
		return &corev1.Pod{}
	case "/Namespace":
		return &corev1.Namespace{}
	case "/Service":
		return &corev1.Service{}
	case "discovery.k8s.io/EndpointSlice":
		return &discoveryv1.EndpointSlice{}
	}
	return nil
}

// typedIdentity reports whether obj survives raw → typed → raw at every path
// the typed schema knows; checked is false for a kind Snellius does not convert.
func typedIdentity(obj map[string]any) (ok, checked bool) {
	av, _ := obj["apiVersion"].(string)
	k, _ := obj["kind"].(string)
	t := typedFor(av, k)
	if t == nil {
		return true, false
	}
	if runtime.DefaultUnstructuredConverter.FromUnstructured(obj, t) != nil {
		return false, true
	}
	back, err := runtime.DefaultUnstructuredConverter.ToUnstructured(t)
	return err == nil && knownWithin(obj, back, reflect.TypeOf(t)), true
}

var (
	marshalerType   = reflect.TypeFor[json.Marshaler]()
	unmarshalerType = reflect.TypeFor[json.Unmarshaler]()
)

// knownWithin reports whether every value of raw at a path that t knows is in back unchanged.
func knownWithin(raw, back any, t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Implements(marshalerType) || reflect.PointerTo(t).Implements(unmarshalerType) {
		return within(raw, back)
	}
	switch t.Kind() {
	case reflect.Struct, reflect.Map:
		rm, ok := raw.(map[string]any)
		if !ok {
			return within(raw, back)
		}
		bm, _ := back.(map[string]any)
		for k, v := range rm {
			var ft reflect.Type
			known := true
			if t.Kind() == reflect.Struct {
				ft, known = jsonField(t, k)
			} else {
				ft = t.Elem()
			}
			if known && !knownWithin(v, bm[k], ft) {
				return false
			}
		}
		return true
	case reflect.Slice:
		rs, ok := raw.([]any)
		if !ok || t.Elem().Kind() == reflect.Uint8 {
			return within(raw, back)
		}
		bs, _ := back.([]any)
		if len(rs) != 0 && len(rs) != len(bs) {
			return false
		}
		for i := range rs {
			if !knownWithin(rs[i], bs[i], t.Elem()) {
				return false
			}
		}
		return true
	}
	return within(raw, back)
}

// jsonField is the type of struct t's field named name in JSON, through inlined embedded structs.
func jsonField(t reflect.Type, name string) (reflect.Type, bool) {
	for i := range t.NumField() {
		f := t.Field(i)
		tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		switch {
		case tag == "-":
		case tag == "" && f.Anonymous:
			et := f.Type
			for et.Kind() == reflect.Pointer {
				et = et.Elem()
			}
			if et.Kind() == reflect.Struct {
				if ft, ok := jsonField(et, name); ok {
					return ft, true
				}
			}
		case tag == name, tag == "" && f.Name == name:
			return f.Type, true
		}
	}
	return nil, false
}

// within reports whether every value of x is in y unchanged; zero values count as absent.
func within(x, y any) bool {
	switch xv := x.(type) {
	case nil:
		return true
	case int64, float64, bool, string:
		if y == nil && reflect.ValueOf(xv).IsZero() {
			return true
		}
	case map[string]any:
		yv, _ := y.(map[string]any)
		for k, v := range xv {
			if !within(v, yv[k]) {
				return false
			}
		}
		return true
	case []any:
		yv, _ := y.([]any)
		if len(xv) == 0 {
			return true
		}
		if len(xv) != len(yv) {
			return false
		}
		for i := range xv {
			if !within(xv[i], yv[i]) {
				return false
			}
		}
		return true
	}
	bx, ex := json.Marshal(x)
	by, ey := json.Marshal(y)
	return ex == nil && ey == nil && bytes.Equal(bx, by)
}
