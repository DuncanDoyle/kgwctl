package redact

import (
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
)

// podSpecRoots are where a kind holds a PodSpec, keyed by apiVersion and kind.
var podSpecRoots = map[string][]string{
	"v1/Pod":             {"spec"},
	"apps/v1/Deployment": {"spec", "template", "spec"},
}

// keptTypedField is a PodSpec path, relative to a podSpecRoots entry, whose
// value stays even below a credential-named key. "[]" is an array element
// and "*" any one map key. A quantity value may be a string that parses as a
// resource.Quantity; any other value stays only as a number.
type keptTypedField struct {
	path     string
	quantity bool
}

// keptTypedFields is the reviewed list of design §14.5 (O7a). Each entry must
// be a field that cannot hold a secret; every other value keeps today's rules.
var keptTypedFields = []keptTypedField{
	{"volumes.[].projected.sources.[].serviceAccountToken.expirationSeconds", false},
	{"volumes.[].projected.defaultMode", false},
	{"volumes.[].projected.sources.[].secret.items.[].mode", false},
	{"volumes.[].secret.defaultMode", false},
	{"volumes.[].secret.items.[].mode", false},
	{"resources.requests.*", true},
	{"resources.limits.*", true},
	{"containers.[].resources.requests.*", true},
	{"containers.[].resources.limits.*", true},
	{"initContainers.[].resources.requests.*", true},
	{"initContainers.[].resources.limits.*", true},
	{"ephemeralContainers.[].resources.requests.*", true},
	{"ephemeralContainers.[].resources.limits.*", true},
}

// keptTyped reports whether v, at the walker's current trail, is a value of
// keptTypedFields in an object of a kind in podSpecRoots.
func (w *walker) keptTyped(v *node) bool {
	if w.mode != modeObject {
		return false
	}
	root, ok := podSpecRoots[w.apiVersion+"/"+w.kind]
	rel := w.trail[w.base:]
	if !ok || len(rel) <= len(root) || !slices.Equal(rel[:len(root)], root) {
		return false
	}
	rel = rel[len(root):]
	for _, f := range keptTypedFields {
		if !matchPath(strings.Split(f.path, "."), rel) {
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
