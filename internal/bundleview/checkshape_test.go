package bundleview

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DuncanDoyle/kgwctl/internal/view"
)

// jsonShape maps each JSON path of t to the kind its value must have, as
// encoding/json reads it. Times and raw JSON are leaves.
func jsonShape(t reflect.Type, prefix string, out map[string]string) {
	switch {
	case t == reflect.TypeFor[time.Time]():
		out[prefix] = "time"
		return
	case t == reflect.TypeFor[json.RawMessage]():
		out[prefix] = "raw"
		return
	}
	switch t.Kind() {
	case reflect.Pointer:
		jsonShape(t.Elem(), prefix, out)
	case reflect.Slice:
		out[prefix] = "list"
		jsonShape(t.Elem(), prefix+"[]", out)
	case reflect.Struct:
		out[prefix] = "object"
		for i := range t.NumField() {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "-" || !f.IsExported() {
				continue
			}
			jsonShape(f.Type, prefix+"."+name, out)
		}
	case reflect.Int, reflect.Int64:
		out[prefix] = "number"
	default:
		out[prefix] = t.Kind().String()
	}
}

// TestCheckShapeMirrorsView pins the recorded report's type check to the
// Check that kgwctl writes: a new or changed field in view.Check must be
// mirrored, or R21 would stop checking it.
func TestCheckShapeMirrorsView(t *testing.T) {
	want, got := map[string]string{}, map[string]string{}
	jsonShape(reflect.TypeFor[view.Check](), "", want)
	jsonShape(reflect.TypeFor[checkShape](), "", got)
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
