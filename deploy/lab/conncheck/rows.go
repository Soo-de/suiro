package main

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
)

// workload is a workload endpoint of Suiro's analysis.
type workload struct {
	Key       model.EndpointKey
	Namespace string
	Name      string
	Labels    map[string]string
}

// port is a declared TCP container port; Name is empty when it has none.
type port struct {
	Name   string
	Number uint16
}

// pod is a running pod with an address.
type pod struct {
	Namespace string
	Name      string
	IP        string
	Labels    map[string]string
	Ports     []port
}

// outcome is what one connection attempt showed.
type outcome string

const (
	connected outcome = "connected"
	refused   outcome = "refused"
	timeout   outcome = "timeout"
	errored   outcome = "errored"
)

// measurement is what the attempts to every destination pod show together.
type measurement string

const (
	open         measurement = "open"
	blocked      measurement = "blocked"
	mixed        measurement = "mixed"
	measureError measurement = "error"
	none         measurement = "none"
)

// result compares Suiro's verdict with a measurement.
type result string

const (
	agree        result = "agree"
	differ       result = "differ"
	undetermined result = "undetermined"
	notMeasured  result = "not-measured"
)

// row is one (source, destination, port) check. An empty Verdict means Suiro
// has no path for it.
type row struct {
	Source      workload
	Destination workload
	Port        port
	Verdict     model.Verdict
	Reasons     []model.ReasonCode
	Measured    measurement
}

// header is what the report says about the run.
type header struct {
	Environment   string
	Baseline      api.AnalysisRef
	LatestAttempt *api.AnalysisRef
	Profile       model.ClusterProfile
	Sources       []api.RegisteredSource
	Timeout       time.Duration
	NotRunning    []workload
}

// parsePods reads `kubectl get pods -A -o json` and keeps the pods in phase
// Running that have an address. Ports are the TCP container ports of all
// containers, deduplicated and ascending.
func parsePods(data []byte) ([]pod, error) {
	var list struct {
		Items []struct {
			Metadata struct {
				Namespace string            `json:"namespace"`
				Name      string            `json:"name"`
				Labels    map[string]string `json:"labels"`
			} `json:"metadata"`
			Spec struct {
				Containers []struct {
					Ports []struct {
						Name          string `json:"name"`
						ContainerPort uint16 `json:"containerPort"`
						Protocol      string `json:"protocol"`
					} `json:"ports"`
				} `json:"containers"`
			} `json:"spec"`
			Status struct {
				Phase string `json:"phase"`
				PodIP string `json:"podIP"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("parse pods: %w", err)
	}
	var pods []pod
	for _, it := range list.Items {
		if it.Status.Phase != "Running" || it.Status.PodIP == "" {
			continue
		}
		byNumber := map[uint16]string{}
		for _, c := range it.Spec.Containers {
			for _, p := range c.Ports {
				if p.Protocol != "" && p.Protocol != "TCP" {
					continue
				}
				if byNumber[p.ContainerPort] == "" {
					byNumber[p.ContainerPort] = p.Name
				}
			}
		}
		p := pod{Namespace: it.Metadata.Namespace, Name: it.Metadata.Name, IP: it.Status.PodIP, Labels: it.Metadata.Labels}
		for n, name := range byNumber {
			p.Ports = append(p.Ports, port{Name: name, Number: n})
		}
		sort.Slice(p.Ports, func(i, j int) bool { return p.Ports[i].Number < p.Ports[j].Number })
		pods = append(pods, p)
	}
	return pods, nil
}

// workloadsOf keeps the workload endpoints, sorted by namespace, then name.
func workloadsOf(endpoints []model.Endpoint) []workload {
	var out []workload
	for _, e := range endpoints {
		if e.Kind != model.EndpointKindWorkload {
			continue
		}
		out = append(out, workload{Key: e.Key, Namespace: e.Namespace, Name: e.Name, Labels: e.Labels})
	}
	sortWorkloads(out)
	return out
}

func sortWorkloads(ws []workload) {
	sort.SliceStable(ws, func(i, j int) bool {
		if ws[i].Namespace != ws[j].Namespace {
			return ws[i].Namespace < ws[j].Namespace
		}
		return ws[i].Name < ws[j].Name
	})
}

// podsOf returns the pods in the workload's namespace whose labels include
// all of the workload's labels.
func podsOf(w workload, pods []pod) []pod {
	var out []pod
	for _, p := range pods {
		if p.Namespace != w.Namespace {
			continue
		}
		match := true
		for k, v := range w.Labels {
			if got, ok := p.Labels[k]; !ok || got != v {
				match = false
				break
			}
		}
		if match {
			out = append(out, p)
		}
	}
	return out
}

// planRows lists one row per ordered pair of distinct workloads and declared
// TCP port of the destination's pods, ordered by source, destination, port. A
// destination without a running pod gets no row; a source without one gets
// rows measured none.
func planRows(workloads []workload, pods []pod) []row {
	ws := slices.Clone(workloads)
	sortWorkloads(ws)
	var rows []row
	for _, src := range ws {
		srcRunning := len(podsOf(src, pods)) > 0
		for _, dst := range ws {
			if src.Key == dst.Key {
				continue
			}
			for _, p := range declaredPorts(podsOf(dst, pods)) {
				r := row{Source: src, Destination: dst, Port: p}
				if !srcRunning {
					r.Measured = none
				}
				rows = append(rows, r)
			}
		}
	}
	return rows
}

// declaredPorts is the union of the pods' ports, ascending by number; a name
// is kept from the first pod that has one.
func declaredPorts(pods []pod) []port {
	byNumber := map[uint16]string{}
	for _, p := range pods {
		for _, pt := range p.Ports {
			if byNumber[pt.Number] == "" {
				byNumber[pt.Number] = pt.Name
			}
		}
	}
	out := make([]port, 0, len(byNumber))
	for n, name := range byNumber {
		out = append(out, port{Name: name, Number: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out
}

// measure folds the attempts to the destination pods into one measurement:
// refused counts as reached, because only a dropped packet times out.
func measure(outcomes []outcome) measurement {
	if len(outcomes) == 0 {
		return none
	}
	reached, timedOut := 0, 0
	for _, o := range outcomes {
		switch o {
		case connected, refused:
			reached++
		case timeout:
			timedOut++
		default:
			return measureError
		}
	}
	switch {
	case timedOut == 0:
		return open
	case reached == 0:
		return blocked
	default:
		return mixed
	}
}

// compare judges Suiro's verdict against a measurement. A missing path ("")
// that was measured is a difference: Suiro's paths cover every pair and port.
func compare(v model.Verdict, m measurement) result {
	if m == measureError || m == none {
		return notMeasured
	}
	switch v {
	case model.Allow:
		if m == open {
			return agree
		}
		return differ
	case model.Deny:
		if m == blocked {
			return agree
		}
		return differ
	case "":
		return differ
	default:
		return undetermined
	}
}

// classify reads one `agnhost connect` run: a nil error is a connection,
// otherwise agnhost's stderr names the failure.
func classify(err error, stderr string) outcome {
	switch {
	case err == nil:
		return connected
	case strings.Contains(stderr, "TIMEOUT"):
		return timeout
	case strings.Contains(stderr, "REFUSED"):
		return refused
	default:
		return errored
	}
}

func (m measurement) word() string {
	if m == "" {
		return string(none)
	}
	return string(m)
}

func endName(w workload) string { return w.Namespace + "/" + w.Name }

func portName(p port) string {
	if p.Name == "" {
		return fmt.Sprintf("tcp/%d", p.Number)
	}
	return fmt.Sprintf("tcp/%d (%s)", p.Number, p.Name)
}

func toggleWord(t model.Toggle) string {
	if t == model.ToggleUnknown {
		return "unknown"
	}
	return string(t)
}

// writeReport writes the header lines, a blank line, the Markdown table with
// one line per row in the order given, and the SUMMARY line.
func writeReport(w io.Writer, h header, rows []row) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Environment: %s\n", h.Environment)
	fmt.Fprintf(&b, "Analysis: %d (%s, %s)\n", h.Baseline.ID, h.Baseline.Status, h.Baseline.CreatedAt.Format(time.RFC3339))
	if h.LatestAttempt != nil {
		fmt.Fprintf(&b, "Latest attempt: %d (%s)\n", h.LatestAttempt.ID, h.LatestAttempt.Status)
	}
	cidrs := make([]string, 0, len(h.Profile.PodCIDRs))
	for _, c := range h.Profile.PodCIDRs {
		cidrs = append(cidrs, c.String())
	}
	fmt.Fprintf(&b, "Profile: cni=%s networkPolicyEnforcement=%s podCIDRs=%s ipBlockAppliesToPods=%s\n",
		h.Profile.CNI, toggleWord(h.Profile.NetworkPolicyEnforcement), strings.Join(cidrs, ","),
		toggleWord(h.Profile.IPBlockAppliesToPods))
	sources := make([]string, 0, len(h.Sources))
	for _, s := range h.Sources {
		rev := s.Revision
		if len(rev) > 7 {
			rev = rev[:7]
		}
		sources = append(sources, fmt.Sprintf("%s/%s@%s", s.Team, s.Application, rev))
	}
	sort.Strings(sources)
	fmt.Fprintf(&b, "Sources: %s\n", strings.Join(sources, ", "))
	fmt.Fprintf(&b, "Probe: agnhost connect, %s timeout, from one pod of the source to every pod of the destination, on each declared TCP container port\n", h.Timeout)
	notRunning := "none"
	if len(h.NotRunning) > 0 {
		names := make([]string, 0, len(h.NotRunning))
		for _, n := range h.NotRunning {
			names = append(names, endName(n))
		}
		notRunning = strings.Join(names, ", ")
	}
	fmt.Fprintf(&b, "Not running: %s\n\n", notRunning)

	b.WriteString("| Source | Destination | Port | Suiro | Measured | Result | Reasons |\n")
	b.WriteString("|---|---|---|---|---|---|---|\n")
	counts := map[result]int{}
	for _, r := range rows {
		res := compare(r.Verdict, r.Measured)
		counts[res]++
		verdict := string(r.Verdict)
		if verdict == "" {
			verdict = "none"
		}
		reasons := make([]string, 0, len(r.Reasons))
		for _, rc := range r.Reasons {
			reasons = append(reasons, string(rc))
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s |\n", endName(r.Source), endName(r.Destination),
			portName(r.Port), verdict, r.Measured.word(), string(res), strings.Join(reasons, ","))
	}
	fmt.Fprintf(&b, "SUMMARY rows=%d agree=%d undetermined=%d differ=%d not-measured=%d\n",
		len(rows), counts[agree], counts[undetermined], counts[differ], counts[notMeasured])
	_, err := io.WriteString(w, b.String())
	return err
}
