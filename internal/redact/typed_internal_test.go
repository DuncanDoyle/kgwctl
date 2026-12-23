package redact

import (
	"slices"
	"strings"
	"testing"
)

// TestKeptTypedPaths lists the paths derived from k8s.io/api and checks the
// known ones, so a new quantity field after a bump shows in the log.
func TestKeptTypedPaths(t *testing.T) {
	for key, want := range map[string][]string{
		"v1/Pod": {
			"spec.volumes.[].secret.defaultMode",
			"spec.volumes.[].projected.sources.[].serviceAccountToken.expirationSeconds",
			"spec.resources.requests.*",
			"spec.resources.limits.*",
			"spec.overhead.*",
			"spec.containers.[].resources.requests.*",
			"spec.containers.[].resources.limits.*",
			"spec.initContainers.[].resources.limits.*",
			"spec.ephemeralContainers.[].resources.requests.*",
			"spec.volumes.[].ephemeral.volumeClaimTemplate.spec.resources.requests.*",
			"status.containerStatuses.[].allocatedResources.*",
			"status.containerStatuses.[].resources.requests.*",
			"status.containerStatuses.[].resources.limits.*",
			"status.initContainerStatuses.[].allocatedResources.*",
			"status.ephemeralContainerStatuses.[].resources.limits.*",
			// Quantities outside a ResourceList.
			"status.nodeAllocatableResourceClaimStatuses.[].resources.*",
			"spec.volumes.[].emptyDir.sizeLimit",
			"spec.containers.[].env.[].valueFrom.resourceFieldRef.divisor",
		},
		"apps/v1/Deployment": {
			"spec.template.spec.volumes.[].secret.items.[].mode",
			"spec.template.spec.overhead.*",
			"spec.template.spec.resources.limits.*",
			"spec.template.spec.containers.[].resources.requests.*",
			"spec.template.spec.initContainers.[].resources.limits.*",
		},
	} {
		var got []string
		quantities := 0
		for _, f := range keptTypedPaths[key] {
			got = append(got, strings.Join(f.path, "."))
			if f.quantity {
				quantities++
			}
		}
		t.Logf("%s: %d paths, %d quantity\n%s", key, len(got), quantities, strings.Join(got, "\n"))
		for _, p := range want {
			if !slices.Contains(got, p) {
				t.Errorf("%s: %s missing", key, p)
			}
		}
	}
}
