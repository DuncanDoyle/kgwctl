package testenv

import (
	"net/http/httptest"
	"testing"
)

// TestMatchPath: Path narrows every rule, a subresource rule included.
func TestMatchPath(t *testing.T) {
	cases := []struct {
		name, method, url string
		m                 Match
		want              bool
	}{
		{"discovery path", "GET", "/apis", Match{Kind: KindDiscovery, Resource: "", Path: "/apis"}, true},
		{"discovery other path", "GET", "/api", Match{Kind: KindDiscovery, Resource: "", Path: "/apis"}, false},
		{"subresource path", "GET", "/api/v1/namespaces/a/pods/p/log", Match{Resource: "pods", Subresource: "log", Path: "/api/v1/namespaces/a/pods/p/log"}, true},
		{"subresource other path", "GET", "/api/v1/namespaces/b/pods/q/log", Match{Resource: "pods", Subresource: "log", Path: "/api/v1/namespaces/a/pods/p/log"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ru := &rule{m: tc.m}
			if got := ru.matches(classify(httptest.NewRequest(tc.method, tc.url, nil))); got != tc.want {
				t.Errorf("matches = %v, want %v", got, tc.want)
			}
		})
	}
}
