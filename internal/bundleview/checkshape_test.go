package bundleview

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DuncanDoyle/kgwctl/internal/view"
)

// typeShape maps each JSON path of t to the kind its value must have, with
// "?" when Go writes it as a pointer, so null may stand for it.
func typeShape(t reflect.Type, prefix string, out map[string]string) {
	nullable := ""
	if t.Kind() == reflect.Pointer {
		t, nullable = t.Elem(), "?"
	}
	switch {
	case t == reflect.TypeFor[time.Time]():
		out[prefix] = "time" + nullable
		return
	case t == reflect.TypeFor[json.RawMessage]():
		// Raw evidence is documented as an object.
		out[prefix] = "any object" + nullable
		return
	}
	switch t.Kind() {
	case reflect.Slice:
		out[prefix] = "list" + nullable
		typeShape(t.Elem(), prefix+"[]", out)
	case reflect.Struct:
		out[prefix] = "object" + nullable
		for i := range t.NumField() {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "-" || !f.IsExported() {
				continue
			}
			typeShape(f.Type, prefix+"."+name, out)
		}
	case reflect.Int, reflect.Int64:
		out[prefix] = "integer" + nullable
	case reflect.String:
		out[prefix] = "string" + nullable
	case reflect.Bool:
		out[prefix] = "boolean" + nullable
	default:
		out[prefix] = t.Kind().String() + nullable
	}
}

// shapeMap flattens s as typeShape does.
func shapeMap(s *shape, prefix, nullable string, out map[string]string) {
	names := map[shapeKind]string{shapeString: "string", shapeBool: "boolean", shapeInt: "integer", shapeTime: "time",
		shapeAnyObject: "any object", shapeList: "list", shapeObject: "object"}
	out[prefix] = names[s.kind] + nullable
	switch s.kind {
	case shapeList:
		shapeMap(s.elem, prefix+"[]", "", out)
	case shapeObject:
		for _, f := range s.fields {
			n := ""
			if f.nullable {
				n = "?"
			}
			shapeMap(f.shape, prefix+"."+f.name, n, out)
		}
	}
}

// TestCheckShapeMirrorsView pins the recorded report's shape check to the
// Check that kgwctl writes: a new or changed field in view.Check must be
// mirrored, or R21 would stop checking it.
func TestCheckShapeMirrorsView(t *testing.T) {
	want, got := map[string]string{}, map[string]string{}
	typeShape(reflect.TypeFor[view.Check](), "", want)
	shapeMap(checkShape, "", "", got)
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: view.Check has %s, checkShape has %q", k, v, got[k])
		}
	}
	for k, v := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("%s: checkShape has %s, view.Check has none", k, v)
		}
	}
}
