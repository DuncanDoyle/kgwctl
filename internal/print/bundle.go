package print

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/DuncanDoyle/snellius/pkg/objects"

	"github.com/DuncanDoyle/kgwctl/internal/bundleview"
)

// maxListed caps the rows of one coverage list in text; JSON lists all.
const maxListed = 20

// notEvaluatedNotes qualifies a not-evaluated name in text, as docs/output.md does.
var notEvaluatedNotes = map[string]string{
	"proxy-admin": "proxy-admin (Envoy admin output outside the config dump's listeners section)",
}

// BundleAnalysisText writes the text view of a bundle analysis (design §6.2,
// §15.5): Bundle, Coverage, Findings recorded at capture, Proxies, Findings
// recomputed offline, Differences and Not evaluated, each saying when it is
// empty, then a summary line.
func BundleAnalysisText(w io.Writer, a bundleview.Analysis) error {
	b := &strings.Builder{}
	writeBundleHeader(b, a.Bundle)
	writeCoverage(b, a.Coverage)
	writeRecorded(b, a.Recorded)
	writeProxies(b, a.Proxies)
	writeRecomputed(b, a.Recomputed)
	writeDifferences(b, a)
	b.WriteString("\nNOT EVALUATED BY THIS VERSION\n")
	if len(a.NotEvaluated) == 0 {
		b.WriteString("  Nothing.\n")
	} else {
		names := make([]string, len(a.NotEvaluated))
		for i, n := range a.NotEvaluated {
			names[i] = firstNonEmpty(notEvaluatedNotes[n], clean(n))
		}
		b.WriteString("  " + strings.Join(names, ", ") + "\n")
		b.WriteString("  Shown in coverage when not ok; never decides a finding.\n")
	}
	b.WriteString("\n" + analysisSummary(a) + "\n")
	_, err := io.WriteString(w, b.String())
	return err
}

func writeBundleHeader(b *strings.Builder, h bundleview.Header) {
	b.WriteString("BUNDLE\n")
	rows := [][]string{{"Format:", strconv.Itoa(h.Format)}}
	written := "unknown"
	if p := h.Producer; p != (bundleview.Producer{}) {
		written = "kgwctl " + version(clean(p.Version))
		var extra []string
		if p.Commit != "" {
			extra = append(extra, "commit "+clean(p.Commit))
		}
		if p.Date != "" {
			extra = append(extra, "built "+clean(p.Date))
		}
		if len(extra) > 0 {
			written += " (" + strings.Join(extra, ", ") + ")"
		}
	}
	rows = append(rows, []string{"Written by:", written})
	start, end := "unknown", "unknown"
	if !h.Capture.Start.IsZero() {
		start = stamp(h.Capture.Start)
	}
	if !h.Capture.End.IsZero() {
		end = stamp(h.Capture.End)
	}
	rows = append(rows, []string{"Captured:", start + " to " + end + " UTC"})

	s := h.Scope
	unknown := map[string]bool{}
	for _, f := range s.Unknown {
		unknown[f] = true
	}
	ns := "all namespaces"
	switch {
	case unknown["namespace"]:
		ns = "unknown"
	case s.Namespace != "":
		ns = clean(s.Namespace) + " (-n)"
	}
	rows = append(rows, []string{"Namespace:", ns})
	rows = append(rows, []string{"Controllers:", boolText(s.AllControllers, "all (--all-controllers)", "the selected installs")})
	rows = append(rows, []string{"Endpoints:", boolText(s.NoEndpoints, "left out (--no-endpoints)", "captured")})
	installs := "none"
	switch {
	case unknown["installs"]:
		installs = "unknown"
	case len(s.Installs) > 0:
		var parts []string
		for _, in := range s.Installs {
			p := clean(in.Namespace) + "/" + clean(in.Deployment)
			var attrs []string
			if in.Chosen != "" {
				attrs = append(attrs, clean(in.Chosen))
			}
			if in.Discovery != "" {
				attrs = append(attrs, "discovery "+clean(in.Discovery))
			}
			if len(attrs) > 0 {
				p += " (" + strings.Join(attrs, ", ") + ")"
			}
			parts = append(parts, p)
		}
		installs = strings.Join(parts, ", ")
	}
	rows = append(rows, []string{"Installs:", installs + omitted(s.InstallsOmitted)})
	wl := "all"
	switch {
	case unknown["workloadNamespaces"]:
		wl = "unknown"
	case len(s.WorkloadNamespaces) > 0:
		wl = cleanJoin(s.WorkloadNamespaces)
	}
	rows = append(rows, []string{"Workload namespaces:", wl + omitted(s.WorkloadNamespacesOmitted)})
	ob := "none"
	switch {
	case unknown["outsideBound"]:
		ob = "unknown"
	case len(s.OutsideBound) > 0:
		ob = cleanJoin(s.OutsideBound) + omitted(s.OutsideBoundOmitted) + " (not collected; a scope exclusion, not a gap)"
	}
	rows = append(rows, []string{"Outside the -n bound:", ob})
	if len(h.Unknown) > 0 {
		rows = append(rows, []string{"Not recorded:", cleanJoin(h.Unknown)})
	}
	table(b, "  ", rows)
}

// boolText words a recorded flag; nil is unknown.
func boolText(v *bool, yes, no string) string {
	switch {
	case v == nil:
		return "unknown"
	case *v:
		return yes
	}
	return no
}

func omitted(n int) string {
	if n > 0 {
		return fmt.Sprintf(" and %d more not listed", n)
	}
	return ""
}

func writeCoverage(b *strings.Builder, c bundleview.Coverage) {
	if len(c.Gaps) == 0 {
		fmt.Fprintf(b, "\nCOVERAGE: %s\n  No gaps.\n", clean(c.Verdict))
	} else {
		fmt.Fprintf(b, "\nCOVERAGE: %s, %d %s\n", clean(c.Verdict), len(c.Gaps), plural(len(c.Gaps), "gap", "gaps"))
		b.WriteString("  Gaps:\n")
		var rows [][]string
		for _, g := range c.Gaps {
			subject := string(g.Kind)
			if g.Subject != "" {
				subject += " " + clean(g.Subject)
			}
			reason := clean(g.Reason)
			if g.Count > 0 {
				reason += fmt.Sprintf(" (%d)", g.Count)
			}
			rows = append(rows, []string{subject, reason})
		}
		table(b, "    ", rows)
	}

	fmt.Fprintf(b, "  Items not used as evidence: %s\n", countOrNone(len(c.Items)))
	var rows [][]string
	for i, it := range c.Items {
		if i == maxListed {
			break
		}
		why := firstNonEmpty(it.Evidence, it.Reason)
		if it.Evidence != "" && it.Error != "" {
			why += ": " + it.Error
		}
		row := []string{clean(it.Path), clean(it.Status)}
		if why != "" {
			row = append(row, clean(why))
		}
		rows = append(rows, row)
	}
	table(b, "    ", rows)
	more(b, "    ", len(c.Items))

	if len(c.Unlisted) > 0 {
		fmt.Fprintf(b, "  Unlisted members (not evidence): %d\n", len(c.Unlisted))
		for i, u := range c.Unlisted {
			if i == maxListed {
				break
			}
			b.WriteString("    " + clean(u) + "\n")
		}
		more(b, "    ", len(c.Unlisted))
	}

	if len(c.Collectors) == 0 {
		b.WriteString("  Collectors: none recorded\n")
	} else {
		b.WriteString("  Collectors:\n")
		rows = nil
		for _, col := range c.Collectors {
			row := []string{clean(col.Name), clean(col.Status)}
			var notes []string
			if col.Reason != "" {
				notes = append(notes, "reason "+clean(col.Reason))
			}
			if col.Error != "" {
				notes = append(notes, clean(col.Error))
			}
			if col.Late > 0 {
				notes = append(notes, fmt.Sprintf("%d late", col.Late))
			}
			if len(notes) > 0 {
				row = append(row, strings.Join(notes, "; "))
			}
			rows = append(rows, row)
		}
		table(b, "    ", rows)
	}

	o := c.Omissions
	var cuts []string
	for _, n := range []struct {
		name  string
		count int
	}{
		{"items", o.Items}, {"replicas", o.Replicas}, {"collectors", o.Collectors}, {"installs", o.Installs},
		{"workload namespaces", o.WorkloadNamespaces}, {"outside-bound namespaces", o.OutsideBound},
		{"discovery selectors", o.DiscoverySelectors}, {"unwatched namespaces", o.DiscoveryUnwatched},
	} {
		if n.count > 0 {
			cuts = append(cuts, fmt.Sprintf("%s %d", n.name, n.count))
		}
	}
	if o.Truncated {
		cuts = append(cuts, "minimal or placeholder manifest")
	}
	rows = [][]string{{"Manifest cuts:", firstNonEmpty(strings.Join(cuts, ", "), "none")}}
	ml := "not recorded"
	if c.MemberLimit != nil {
		ml = fmt.Sprintf("%d, %d refused", c.MemberLimit.Limit, c.MemberLimit.Refused)
	}
	rows = append(rows, []string{"Member limit:", ml})
	pi := "not recorded"
	switch p := c.ProxyInventory; {
	case p == nil:
	case !p.Valid:
		pi = "invalid: status " + strconv.Quote(clean(p.Status)) + " needs a known status and a count of at least zero"
	default:
		pi = fmt.Sprintf("%s, %d %s", clean(p.Status), *p.Replicas, plural(*p.Replicas, "proxy replica", "proxy replicas"))
	}
	rows = append(rows, []string{"Proxy inventory:", pi})
	rows = append(rows, []string{"Finalization:", firstNonEmpty(clean(c.Finalization), "not recorded")})
	var meta []string
	for _, m := range c.Metadata {
		state := "ok"
		switch {
		case !m.Present:
			state = "missing"
		case !m.Valid:
			state = "invalid"
		case m.Clipped:
			state = "clipped"
		case m.Partial:
			state = "partial"
		}
		meta = append(meta, clean(m.Name)+" "+state)
	}
	rows = append(rows, []string{"Format metadata:", strings.Join(meta, ", ")})
	var excl []string
	for _, e := range c.Exclusions {
		excl = append(excl, fmt.Sprintf("%s %s %d", clean(e.Kind), clean(e.Reason), e.Count))
	}
	rows = append(rows, []string{"Exclusions (not gaps):", firstNonEmpty(strings.Join(excl, ", "), "none")})
	if len(c.Missing) > 0 {
		rows = append(rows, []string{"Missing inputs (format 0):", cleanJoin(c.Missing)})
	}
	table(b, "  ", rows)
	writeFacts(b, c)
}

// writeFacts prints the lists not proven and the unknown writer facts, after
// the coverage table so its columns keep their width.
func writeFacts(b *strings.Builder, c bundleview.Coverage) {
	if c.Lists != nil {
		fmt.Fprintf(b, "  Lists not proven (not gaps): %s\n", countOrNone(len(c.Lists)))
		var rows [][]string
		for i, l := range c.Lists {
			if i == maxListed {
				break
			}
			domain := clean(l.Domain)
			if l.Namespace != "" {
				domain += " " + clean(l.Namespace)
			}
			status := clean(l.Status)
			if l.ListReason != "" {
				status += " (" + clean(l.ListReason) + ")"
			}
			rows = append(rows, []string{clean(l.ID), clean(l.Resource), domain, status, clean(l.Reason)})
		}
		table(b, "    ", rows)
		more(b, "    ", len(c.Lists))
	}
	fmt.Fprintf(b, "  Unknown facts (not gaps): %s\n", countOrNone(len(c.UnknownFacts)))
	var rows [][]string
	for _, f := range c.UnknownFacts {
		fact := clean(f.Fact)
		if f.Subject != "" {
			fact += " " + clean(f.Subject)
		}
		reason := clean(f.Reason)
		if f.Count > 0 {
			reason += fmt.Sprintf(" (%d)", f.Count)
		}
		rows = append(rows, []string{fact, reason})
	}
	table(b, "    ", rows)
}

func countOrNone(n int) string {
	if n == 0 {
		return "none"
	}
	return strconv.Itoa(n)
}

// more notes the rows a capped list leaves out, at the list's indent.
func more(b *strings.Builder, indent string, n int) {
	if n > maxListed {
		fmt.Fprintf(b, "%s... and %d more; -o json lists all\n", indent, n-maxListed)
	}
}

func writeRecorded(b *strings.Builder, r bundleview.Recorded) {
	b.WriteString("\nFINDINGS RECORDED AT CAPTURE\n")
	if !r.Usable {
		why := clean(r.Reason)
		if r.Error != "" {
			why += ": " + clean(r.Error)
		}
		fmt.Fprintf(b, "  The check report is not usable (%s); no recorded finding is shown.\n", why)
		return
	}
	var head []string
	if !r.GeneratedAt.IsZero() {
		head = append(head, "checked "+stamp(r.GeneratedAt)+" UTC")
	}
	if p := r.Producer; p != nil {
		head = append(head, "kgwctl "+version(clean(p.Kgwctl)))
		if p.Snellius != "" {
			head = append(head, "Snellius "+version(clean(p.Snellius)))
		}
	} else {
		head = append(head, "producer not recorded")
	}
	if r.Incomplete {
		head = append(head, "incomplete inputs")
	}
	head = append(head, "schema "+clean(r.SchemaVersion))
	b.WriteString("  Check report: " + strings.Join(head, " · ") + "\n")
	fmt.Fprintf(b, "  %d %s, %d %s, %d info\n", r.Counts.Error, plural(r.Counts.Error, "error", "errors"),
		r.Counts.Warning, plural(r.Counts.Warning, "warning", "warnings"), r.Counts.Info)
	n := 0
	for _, in := range r.Installs {
		n += len(in.Findings)
	}
	if n == 0 {
		b.WriteString("  No recorded findings.\n")
		return
	}
	for _, in := range r.Installs {
		if len(in.Findings) == 0 {
			continue
		}
		fmt.Fprintf(b, "  Install %s/%s · state: %s\n", clean(in.Namespace), clean(in.Name), clean(in.State))
		var rows [][]string
		for _, f := range in.Findings {
			res := ""
			if f.Resource != nil {
				res = clean(f.Resource.Kind) + " " + clean(f.Resource.Namespace)
				if f.Resource.Namespace != "" {
					res += "/"
				}
				res += clean(f.Resource.Name)
			}
			rows = append(rows, []string{clean(f.Severity), clean(f.Code), res, clean(f.Message)})
		}
		table(b, "    ", rows)
	}
}

func writeProxies(b *strings.Builder, ps []bundleview.Proxy) {
	fmt.Fprintf(b, "\nPROXIES (%d)\n", len(ps))
	if len(ps) == 0 {
		b.WriteString("  No proxy replica in the inventory. Coverage shows whether the inventory is complete.\n")
		return
	}
	for _, p := range ps {
		head := "  " + clean(p.Namespace) + "/" + clean(p.Pod)
		if p.Owner != "" {
			head += "  owner " + clean(p.Owner)
		}
		if p.UID != "" {
			head += "  uid " + clean(p.UID)
		}
		b.WriteString(head + "\n")
		if !p.Usable {
			why := clean(p.Reason)
			if p.Error != "" {
				why += ": " + clean(p.Error)
			}
			fmt.Fprintf(b, "    Config dump: not usable (%s)\n", why)
		} else {
			fmt.Fprintf(b, "    Config dump: usable · endpoints %s\n", clean(p.Endpoints))
			if s := p.Sections; s != nil {
				ev := "complete"
				switch {
				case !s.Eligible:
					ev = "not usable (" + clean(p.Reason) + ")"
				case !s.Complete:
					ev = "incomplete (" + clean(p.Reason) + ")"
				}
				fmt.Fprintf(b, "    Listener evidence: %s · used section %d, last %d\n", ev, s.Used, s.Last)
			}
			switch {
			case len(p.Listeners) > 0:
			case p.Sections != nil && p.Sections.Eligible:
				b.WriteString("    The listeners section is empty.\n")
			default:
				b.WriteString("    No listener evidence.\n")
			}
			for _, l := range p.Listeners {
				line := []string{clean(l.ID), clean(l.Name), clean(l.Status)}
				var flags []string
				if l.Updating {
					flags = append(flags, "updating")
				}
				if l.Draining {
					flags = append(flags, "draining")
				}
				if l.LastUpdated != "" {
					flags = append(flags, "last updated "+clean(l.LastUpdated))
				}
				if len(flags) > 0 {
					line = append(line, strings.Join(flags, ", "))
				}
				b.WriteString("    " + strings.Join(line, "  ") + "\n")
				if l.Error != nil {
					e := "      Envoy error: " + clean(l.Error.Details)
					if l.Error.LastAttempt != "" {
						e += " (last attempt " + clean(l.Error.LastAttempt) + ")"
					}
					b.WriteString(e + "\n")
				}
			}
		}
		routes := clean(p.Routes)
		if p.RoutesReason != "" {
			routes += " (" + clean(p.RoutesReason) + ")"
		}
		fmt.Fprintf(b, "    Routes: %s · Convergence: %s\n", routes, clean(p.Convergence))
	}
}

// writeRecomputed prints the offline recompute (design §15.5): per install
// the evaluated branches, the findings with their evidence and a count of the
// other branches; then the selection, Snellius's notes by reason and the
// adapter rejections.
func writeRecomputed(b *strings.Builder, r bundleview.Recomputed) {
	b.WriteString("\nFINDINGS RECOMPUTED OFFLINE\n")
	if !r.Ran {
		fmt.Fprintf(b, "  The offline run did not run (%s).\n", clean(r.Error))
		return
	}
	fmt.Fprintf(b, "  Snellius %s · now %s UTC · convergence %s\n", version(clean(r.Snellius)), stamp(r.Now), clean(r.Convergence))
	if len(r.Installs) == 0 {
		b.WriteString("  No install in the result.\n")
	}
	for _, in := range r.Installs {
		fmt.Fprintf(b, "  Install %s · state: %s\n", clean(in.Install), clean(in.State))
		writeRecomputedInstall(b, in, r.Evaluated)
	}
	if s := r.Selection; s != nil {
		fmt.Fprintf(b, "  Selection: %d selected, %d decided, shortfall %d\n", s.Selected, s.Decided, s.Shortfall)
		for _, si := range s.Installs {
			line := clean(si.Namespace) + "/" + clean(si.Deployment)
			var attrs []string
			if si.Chosen != "" {
				attrs = append(attrs, clean(si.Chosen))
			}
			if si.Found != "" {
				attrs = append(attrs, "found "+clean(si.Found))
			}
			if len(attrs) > 0 {
				line += " (" + strings.Join(attrs, ", ") + ")"
			}
			b.WriteString("    " + line + "\n")
		}
		if s.Reason != "" {
			b.WriteString("    Detection facts not usable: " + clean(s.Reason) + "\n")
		}
	}
	fmt.Fprintf(b, "  Snellius notes (not gaps): %s\n", countOrNone(len(r.Coverage)))
	// Notes grow with the manifest, so text groups them by reason in first-seen order.
	var reasons []string
	counts := map[string]int{}
	for _, n := range r.Coverage {
		reason := clean(n.Reason)
		if counts[reason] == 0 {
			reasons = append(reasons, reason)
		}
		counts[reason]++
	}
	for i, reason := range reasons {
		if i == maxListed {
			break
		}
		fmt.Fprintf(b, "    %s (%d)\n", reason, counts[reason])
	}
	more(b, "    ", len(reasons))
	fmt.Fprintf(b, "  Adapter rejections: %s\n", countOrNone(len(r.AdapterRejections)))
}

// writeRecomputedInstall prints one result install: each evaluated branch
// and its outcome, the findings, and the other branches as counts.
func writeRecomputedInstall(b *strings.Builder, in bundleview.RecomputedInstall, evaluated []bundleview.Branch) {
	var rows [][]string
	for _, e := range evaluated {
		outcome := "not reported"
		for _, br := range in.Branches {
			if br.Check == e.Check && br.Branch == e.Branch {
				outcome = clean(br.State)
				if br.Reason != "" {
					outcome += " (" + clean(br.Reason) + ")"
				}
				break
			}
		}
		rows = append(rows, []string{clean(e.Check) + "/" + clean(e.Branch), outcome})
	}
	b.WriteString("    Evaluated branches:\n")
	table(b, "      ", rows)
	if len(in.Findings) == 0 {
		b.WriteString("    No recomputed findings.\n")
	}
	for _, f := range in.Findings {
		head := []string{clean(f.Severity), clean(f.Code)}
		if res := refText(f.Resource); res != "" {
			head = append(head, res)
		}
		head = append(head, clean(f.Message))
		b.WriteString("    " + strings.Join(head, "  ") + "\n")
		for _, l := range cleanLines(f.Detail) {
			if l != "" {
				b.WriteString("      " + l + "\n")
			}
		}
		if len(f.Evidence) > 0 {
			b.WriteString("      Evidence: " + clean(string(f.Evidence)) + "\n")
		}
	}
	decided, notChecked := 0, 0
	for _, br := range in.Branches {
		if slices.Contains(evaluated, bundleview.Branch{Check: br.Check, Branch: br.Branch}) {
			continue
		}
		if br.State == bundleview.BranchDecided {
			decided++
		} else {
			notChecked++
		}
	}
	other := fmt.Sprintf("%d could not check", notChecked)
	if decided > 0 {
		other = fmt.Sprintf("%d decided, %s", decided, other)
	}
	b.WriteString("    Other branches: " + other + "\n")
}

// writeDifferences prints one line per difference: class, code, resource,
// both severities, and the compare state when not present or the reason.
func writeDifferences(b *strings.Builder, a bundleview.Analysis) {
	r := a.Recomputed
	switch {
	case !r.Ran:
		b.WriteString("\nDIFFERENCES\n  Not compared: the offline run did not run.\n")
		return
	case !r.Compared:
		b.WriteString("\nDIFFERENCES\n  Not compared: the check report is not usable.\n")
		return
	}
	fmt.Fprintf(b, "\nDIFFERENCES (%d)\n", len(a.Differences))
	if len(a.Differences) == 0 {
		b.WriteString("  None: the recorded and recomputed findings agree.\n")
		return
	}
	// Recorded messages by install and finding ID, to tell resource-less rows apart.
	messages := map[[2]string]string{}
	for _, in := range a.Recorded.Installs {
		for _, f := range in.Findings {
			messages[[2]string{f.Install, f.ID}] = f.Message
		}
	}
	var rows [][]string
	for i, d := range a.Differences {
		if i == maxListed {
			break
		}
		code, res, recSev, recompSev, msg := "", "", "none", "none", ""
		var notes []string
		if d.Reason != "" {
			notes = append(notes, clean(d.Reason))
		}
		if rc := d.Recomputed; rc != nil {
			code, res, recompSev, msg = clean(rc.Code), refText(rc.Resource), clean(rc.Severity), rc.Message
		}
		if rd := d.Recorded; rd != nil {
			code, recSev = clean(rd.Code), clean(rd.Severity)
			if rd.Resource != nil {
				res = refText(rd.Resource)
			}
			if rd.CompareState != bundleview.CompareStatePresent {
				notes = append(notes, "compare "+clean(rd.CompareState))
			}
			msg = firstNonEmpty(messages[[2]string{rd.Install, rd.ID}], msg)
		}
		row := []string{clean(d.Class), code, firstNonEmpty(res, "-"), "recorded " + recSev, "recomputed " + recompSev}
		if len(notes) > 0 {
			row = append(row, strings.Join(notes, "; "))
		}
		if res == "" && msg != "" {
			row = append(row, `"`+clean(msg)+`"`)
		}
		rows = append(rows, row)
	}
	table(b, "  ", rows)
	more(b, "  ", len(a.Differences))
}

// refText words a finding's resource as "Kind namespace/name"; "" for none.
func refText(r *objects.Ref) string {
	if r == nil {
		return ""
	}
	return clean(r.Kind) + " " + clean(r.String())
}

// analysisSummary is the closing line: the findings and the coverage verdict.
func analysisSummary(a bundleview.Analysis) string {
	recorded := 0
	if a.Recorded.Usable {
		recorded = a.Recorded.Counts.Error + a.Recorded.Counts.Warning
	}
	listeners := 0
	for _, p := range a.Proxies {
		for _, l := range p.Listeners {
			if l.HasError() {
				listeners++
			}
		}
	}
	var parts []string
	if recorded > 0 {
		parts = append(parts, fmt.Sprintf("%d recorded %s", recorded, plural(recorded, "finding", "findings")))
	}
	if n := a.Recomputed.FindingCount(); n > 0 {
		parts = append(parts, fmt.Sprintf("%d recomputed %s", n, plural(n, "finding", "findings")))
	}
	if listeners > 0 {
		parts = append(parts, fmt.Sprintf("%d %s with Envoy errors", listeners, plural(listeners, "listener", "listeners")))
	}
	findings := firstNonEmpty(strings.Join(parts, ", "), "No findings")
	cov := "coverage complete"
	if n := len(a.Coverage.Gaps); n > 0 {
		cov = fmt.Sprintf("coverage incomplete (%d %s)", n, plural(n, "gap", "gaps"))
	}
	return findings + "; " + cov + "."
}

func cleanJoin(ss []string) string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = clean(s)
	}
	return strings.Join(out, ", ")
}
