package load

import (
	"github.com/DuncanDoyle/snellius/pkg/install"
	appsv1 "k8s.io/api/apps/v1"
)

// Detectors maps the ID of each install a detector returned to that
// detector's name.
type Detectors map[string]string

// Recording returns ds wrapped so that each Detect that returns an install
// records the detector under the install's ID in rec. Discover stops at the
// first detector that returns one, so rec names the detector it used.
func Recording(ds []install.Detector, rec Detectors) []install.Detector {
	out := make([]install.Detector, len(ds))
	for i, d := range ds {
		out[i] = recordingDetector{d, rec}
	}
	return out
}

// recordingDetector is a Detector that records the installs it returns.
type recordingDetector struct {
	install.Detector
	rec Detectors
}

// Detect implements install.Detector.
func (d recordingDetector) Detect(dep *appsv1.Deployment) (install.Install, bool) {
	in, ok := d.Detector.Detect(dep)
	if ok {
		d.rec[in.ID()] = d.Name()
	}
	return in, ok
}
