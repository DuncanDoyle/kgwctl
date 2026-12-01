package bundleview

import (
	"slices"
	"strconv"
	"time"

	"github.com/DuncanDoyle/kgwbundle"
)

// Scope field names, as Scope.Unknown lists them.
const (
	fieldNamespace          = "namespace"
	fieldAllControllers     = "allControllers"
	fieldNoEndpoints        = "noEndpoints"
	fieldInstalls           = "installs"
	fieldWorkloadNamespaces = "workloadNamespaces"
	fieldOutsideBound       = "outsideBound"
)

// Header field names, as Header.Unknown lists them.
const (
	fieldProducer     = "producer"
	fieldCaptureStart = "capture.start"
	fieldCaptureEnd   = "capture.end"
)

// Header is the bundle section: what wrote the bundle, when and with which
// scope (R4). A value the manifest does not record is absent, never zero.
type Header struct {
	// Format is the bundle format version; 0 for kgwctl v0.1.x bundles.
	Format int `json:"format"`
	// Producer is the kgwctl build that wrote the bundle.
	Producer Producer `json:"producer,omitzero"`
	Capture  Capture  `json:"capture"`
	Scope    Scope    `json:"scope"`
	// Unknown names the header fields the manifest does not record:
	// "producer", "capture.start", "capture.end".
	Unknown []string `json:"unknown,omitempty"`
}

// Producer is the kgwctl build recorded in the manifest.
type Producer struct {
	Version string `json:"version,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Date    string `json:"date,omitempty"`
}

// Capture is the capture window: when the run started and ended.
type Capture struct {
	Start time.Time `json:"start,omitzero"`
	End   time.Time `json:"end,omitzero"`
}

// Scope is the resolved scope of the run. A field named in Unknown is not
// recorded and reads as absent, not as its zero value.
type Scope struct {
	// Namespace is the -n bound; empty means all namespaces.
	Namespace string `json:"namespace,omitempty"`
	// AllControllers is --all-controllers: ownership and discovery scope off.
	AllControllers *bool `json:"allControllers,omitempty"`
	// NoEndpoints is --no-endpoints: no endpoint data was captured.
	NoEndpoints     *bool     `json:"noEndpoints,omitempty"`
	Installs        []Install `json:"installs,omitempty"`
	InstallsOmitted int       `json:"installsOmitted,omitempty"`
	// WorkloadNamespaces bounds workload collection; empty means all.
	WorkloadNamespaces        []string `json:"workloadNamespaces,omitempty"`
	WorkloadNamespacesOmitted int      `json:"workloadNamespacesOmitted,omitempty"`
	// OutsideBound are backend namespaces the -n bound leaves out: a scope
	// exclusion, not a gap.
	OutsideBound        []string `json:"outsideBound,omitempty"`
	OutsideBoundOmitted int      `json:"outsideBoundOmitted,omitempty"`
	// Unknown names the fields the manifest does not record.
	Unknown []string `json:"unknown,omitempty"`
}

// Install is one controller install in the scope.
type Install struct {
	Namespace  string `json:"namespace"`
	Deployment string `json:"deployment"`
	// Chosen is "flag" or "detected".
	Chosen string `json:"chosen,omitempty"`
	// Discovery is the discovery scope mode, for example "all" or "selectors".
	Discovery string `json:"discovery,omitempty"`
}

// newHeader builds the header from m. A truncated manifest (the writer's
// minimal or placeholder form) drops scope fields, so only what it still
// holds is shown; the rest is listed in Scope.Unknown.
func newHeader(m kgwbundle.Manifest) Header {
	h := Header{
		Format:   m.FormatVersion,
		Producer: Producer(m.Build),
		Capture:  Capture{Start: m.Start, End: m.End},
		Scope:    newScope(m),
	}
	if h.Producer == (Producer{}) {
		h.Unknown = append(h.Unknown, fieldProducer)
	}
	if h.Capture.Start.IsZero() {
		h.Unknown = append(h.Unknown, fieldCaptureStart)
	}
	if h.Capture.End.IsZero() {
		h.Unknown = append(h.Unknown, fieldCaptureEnd)
	}
	return h
}

func newScope(m kgwbundle.Manifest) Scope {
	ms, cut := m.Scope, m.Truncated
	var s Scope
	unknown := func(field string) { s.Unknown = append(s.Unknown, field) }

	// The minimal manifest keeps -n and the install names; the placeholder
	// keeps neither, and the two can't be told apart when they are empty.
	if !cut || ms.Namespace != "" {
		s.Namespace = ms.Namespace
	} else {
		unknown(fieldNamespace)
	}
	// The minimal manifest drops the resolved value but may keep the flag.
	if !cut {
		s.AllControllers = &ms.AllControllers
	} else if s.AllControllers = flagBool(m.Flags, "all-controllers", true); s.AllControllers == nil {
		unknown(fieldAllControllers)
	}
	if s.NoEndpoints = flagBool(m.Flags, "no-endpoints", cut); s.NoEndpoints == nil {
		unknown(fieldNoEndpoints)
	}
	if !cut || len(ms.Installs) > 0 {
		for _, in := range ms.Installs {
			s.Installs = append(s.Installs, Install{Namespace: in.Namespace, Deployment: in.Deployment, Chosen: in.Chosen, Discovery: in.Discovery.Mode})
		}
	} else {
		unknown(fieldInstalls)
	}
	s.InstallsOmitted = ms.InstallsOmitted
	if cut {
		unknown(fieldWorkloadNamespaces)
	} else {
		s.WorkloadNamespaces = slices.Clone(ms.WorkloadNamespaces)
		s.WorkloadNamespacesOmitted = ms.WorkloadNamespacesOmitted
	}
	// Format 0 never records outsideBound.
	if cut || m.FormatVersion == 0 {
		unknown(fieldOutsideBound)
	} else {
		s.OutsideBound = slices.Clone(ms.OutsideBound)
		s.OutsideBoundOmitted = ms.OutsideBoundOmitted
	}
	return s
}

// flagBool returns the recorded boolean value of flag name. A flag that is
// not set reads as false, unless absentUnknown; a value that isn't a
// boolean, or one recorded by name only, reads as unknown (nil).
func flagBool(flags []kgwbundle.FlagValue, name string, absentUnknown bool) *bool {
	for _, f := range flags {
		if f.Name != name {
			continue
		}
		if f.Value == nil {
			return nil
		}
		if v, err := strconv.ParseBool(*f.Value); err == nil {
			return &v
		}
		return nil
	}
	if absentUnknown {
		return nil
	}
	return new(bool)
}
