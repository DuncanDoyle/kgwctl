package bundle_test

import (
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/DuncanDoyle/kgwctl/pkg/bundle"
)

// TestDownstreamContract compiles against pkg/bundle as a downstream build
// does, from outside the package: typed Source and Replica fields, ValidatePath
// and ErrInvalidPath keep their shape.
func TestDownstreamContract(t *testing.T) {
	src := bundle.Source{
		Namespace: "gw", Pod: "p-0", UID: types.UID("u-0"), Container: "envoy",
		Operation: bundle.OpConfigDump, Identity: bundle.IdentityVerified,
	}
	var uid types.UID = src.UID
	var op bundle.Op = src.Operation
	if uid != "u-0" || op.String() != "config-dump" {
		t.Errorf("source = %+v", src)
	}

	r := bundle.Replica{
		Namespace: "gw", Pod: "p-0", UID: types.UID("u-0"), Role: bundle.RoleProxy, Identity: bundle.IdentitySelector,
		Phase: corev1.PodRunning, Containers: []bundle.Container{{Name: "envoy"}}, StartTime: time.Unix(0, 0),
	}
	var phase corev1.PodPhase = r.Phase
	if phase != corev1.PodRunning || r.UID != uid {
		t.Errorf("replica = %+v", r)
	}

	if err := bundle.ValidatePath(bundle.Path{bundle.ProxiesDir, "gw", "p-0", bundle.ConfigDumpFile}); err != nil {
		t.Errorf("valid path: %v", err)
	}
	for _, p := range []bundle.Path{nil, {bundle.ManifestFile}, {"..", "x"}} {
		if err := bundle.ValidatePath(p); !errors.Is(err, bundle.ErrInvalidPath) {
			t.Errorf("ValidatePath(%q) = %v, want ErrInvalidPath", p, err)
		}
	}
}
