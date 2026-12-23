package bundleview

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DuncanDoyle/kgwbundle"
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

// TestCheckShapeMirrorsView pins kgwbundle's shape check of the recorded
// report to the Check that kgwctl writes: a new or changed field in
// view.Check must be mirrored there, or R21 would stop checking it. A
// lenient field (compare) is read by its own decoder, so any type, or none,
// matches it.
func TestCheckShapeMirrorsView(t *testing.T) {
	want, got := map[string]string{}, kgwbundle.CheckReportShape()
	typeShape(reflect.TypeFor[view.Check](), "", want)
	lenient := func(k string) bool {
		for p, v := range got {
			if v == "lenient" && (k == p || strings.HasPrefix(k, p+".") || strings.HasPrefix(k, p+"[")) {
				return true
			}
		}
		return false
	}
	for k, v := range want {
		if got[k] != v && !lenient(k) {
			t.Errorf("%s: view.Check has %s, kgwbundle's shape has %q", k, v, got[k])
		}
	}
	for k, v := range got {
		if _, ok := want[k]; !ok && v != "lenient" {
			t.Errorf("%s: kgwbundle's shape has %s, view.Check has none", k, v)
		}
	}
}
