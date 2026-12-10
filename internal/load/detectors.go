package load

import (
	"github.com/DuncanDoyle/snellius/pkg/install"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/types"
)

// Detectors maps the UID of each controller Deployment a detector returned an
// install for to that detector's name. Two installs can share an ID, but not
// a Deployment.
type Detectors map[types.UID]string

// Recording returns ds wrapped so that each Detect that returns an install
// records the detector under the UID of the Deployment it was given in rec.
// Discover stops at the first detector that returns one, so rec names the
// detector it used.
func Recording(ds []install.Detector, rec Detectors) []install.Detector {
	out := make([]install.Detector, len(ds))
	for i, d := range ds {
		out[i] = recordingDetector{d, rec}
	}
	return out
}

// recordingDetector is a Detector that records the Deployments it claims.
type recordingDetector struct {
	install.Detector
	rec Detectors
}

// Detect implements install.Detector.
func (d recordingDetector) Detect(dep *appsv1.Deployment) (install.Install, bool) {
	in, ok := d.Detector.Detect(dep)
	if ok {
		d.rec[dep.UID] = d.Name()
	}
	return in, ok
}
