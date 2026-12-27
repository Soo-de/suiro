package api

import (
	"encoding/base64"
	"net/url"
	"strconv"
	"strings"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

// parseID parses an analysis id: a positive decimal integer without sign or
// leading zero that fits in int64.
func parseID(s string) (model.AnalysisID, bool) {
	if s == "" || s[0] < '1' || s[0] > '9' {
		return 0, false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return model.AnalysisID(n), true
}

// pathQuery is the parsed query of listPaths.
type pathQuery struct {
	namespaces  []string
	srcNS       []string
	dstNS       []string
	endpoint    model.EndpointKey
	source      model.EndpointKey
	destination model.EndpointKey
	ports       *model.PortRange
	verdicts    []model.Verdict
	limit       int
	after       model.PathKey
}

// analysesQuery is the parsed query of listAnalyses.
type analysesQuery struct {
	filter store.AnalysisFilter
	before model.AnalysisID
	limit  int
}

// paramError is a rejected query parameter; its text is the response detail.
type paramError string

func (e paramError) Error() string { return string(e) }

const (
	defaultLimit = 200
	maxLimit     = 1000
)

const (
	msgMalformedQuery = "The query string is malformed."
	msgPorts          = `The ports parameter must be "<tcp|udp>/<port>" or "<tcp|udp>/<from>-<to>", ports 0 to 65535 and from below to.`
	msgVerdict        = "verdict must be allow, deny, placement or unknown."
	msgLimit          = "limit must be between 1 and 1000."
	msgCursor         = "cursor is not the next of an earlier page."
	msgKind           = "kind must be baseline or pr."
	msgPullRequest    = "pullRequest must be a positive integer."
)

// single returns the value of a parameter that may appear at most once. ok is
// false when it is absent; a repeated or empty value is a paramError.
func single(q url.Values, name string) (value string, ok bool, err error) {
	vs := q[name]
	switch {
	case len(vs) == 0:
		return "", false, nil
	case len(vs) > 1:
		return "", false, paramError("The " + name + " parameter must be given once.")
	case vs[0] == "":
		return "", false, paramError("The " + name + " parameter must not be empty.")
	}
	return vs[0], true, nil
}

// parseQuery parses a raw query string; unknown parameters stay in the result
// and are ignored by the callers.
func parseQuery(raw string) (url.Values, error) {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return nil, paramError(msgMalformedQuery)
	}
	return q, nil
}

// parsePathQuery parses the listPaths parameters, reporting the first
// failure in the order namespace, sourceNamespace, destinationNamespace,
// endpoint, source, destination, ports, verdict, limit, cursor.
func parsePathQuery(raw string) (pathQuery, error) {
	q, err := parseQuery(raw)
	if err != nil {
		return pathQuery{}, err
	}
	var pq pathQuery
	for _, ns := range q["namespace"] {
		if ns == "" {
			return pq, paramError("The namespace parameter must not be empty.")
		}
		pq.namespaces = append(pq.namespaces, ns)
	}
	for _, f := range []struct {
		name string
		to   *[]string
	}{{"sourceNamespace", &pq.srcNS}, {"destinationNamespace", &pq.dstNS}} {
		for _, ns := range q[f.name] {
			if ns == "" {
				return pq, paramError("The " + f.name + " parameter must not be empty.")
			}
			*f.to = append(*f.to, ns)
		}
	}
	for _, f := range []struct {
		name string
		to   *model.EndpointKey
	}{{"endpoint", &pq.endpoint}, {"source", &pq.source}, {"destination", &pq.destination}} {
		v, _, err := single(q, f.name)
		if err != nil {
			return pq, err
		}
		*f.to = model.EndpointKey(v)
	}
	if v, ok, err := single(q, "ports"); err != nil {
		return pq, err
	} else if ok {
		r, perr := parsePorts(v)
		if perr != nil {
			return pq, perr
		}
		pq.ports = &r
	}
	for _, v := range q["verdict"] {
		if v == "" {
			return pq, paramError("The verdict parameter must not be empty.")
		}
		verdict, ok := parseVerdict(v)
		if !ok {
			return pq, paramError(msgVerdict)
		}
		pq.verdicts = append(pq.verdicts, verdict)
	}
	if pq.limit, err = parseLimit(q); err != nil {
		return pq, err
	}
	if v, ok, err := single(q, "cursor"); err != nil {
		return pq, err
	} else if ok {
		k, cerr := decodeCursor(v)
		if cerr != nil {
			return pq, cerr
		}
		pq.after = k
	}
	return pq, nil
}

// parseLimit returns the page size asked for, or the default without one.
func parseLimit(q url.Values) (int, error) {
	v, ok, err := single(q, "limit")
	if err != nil || !ok {
		return defaultLimit, err
	}
	n, aerr := strconv.Atoi(v)
	if aerr != nil || n < 1 || n > maxLimit {
		return 0, paramError(msgLimit)
	}
	return n, nil
}

// parseAnalysesQuery parses the listAnalyses parameters, reporting the first
// failure in the order environment, kind, repoURL, pullRequest, limit, cursor.
func parseAnalysesQuery(raw string) (analysesQuery, error) {
	var aq analysesQuery
	q, err := parseQuery(raw)
	if err != nil {
		return aq, err
	}
	if aq.filter.Environment, _, err = single(q, "environment"); err != nil {
		return aq, err
	}
	if v, ok, err := single(q, "kind"); err != nil {
		return aq, err
	} else if ok {
		aq.filter.Kind = model.AnalysisKind(v)
		if aq.filter.Kind != model.AnalysisBaseline && aq.filter.Kind != model.AnalysisPullRequest {
			return aq, paramError(msgKind)
		}
	}
	if aq.filter.RepoURL, _, err = single(q, "repoURL"); err != nil {
		return aq, err
	}
	if v, ok, err := single(q, "pullRequest"); err != nil {
		return aq, err
	} else if ok {
		// A pull request number is written like an analysis id.
		n, valid := parseID(v)
		if !valid {
			return aq, paramError(msgPullRequest)
		}
		aq.filter.PullRequest = int(n)
	}
	if aq.limit, err = parseLimit(q); err != nil {
		return aq, err
	}
	if v, ok, err := single(q, "cursor"); err != nil {
		return aq, err
	} else if ok {
		if aq.before, err = decodeAnalysisCursor(v); err != nil {
			return aq, err
		}
	}
	return aq, nil
}

func parseVerdict(s string) (model.Verdict, bool) {
	switch v := model.Verdict(s); v {
	case model.Allow, model.Deny, model.PlacementDependent, model.Unknown:
		return v, true
	}
	return "", false
}

// parsePorts parses "<tcp|udp>/<port>" or "<tcp|udp>/<from>-<to>".
func parsePorts(s string) (model.PortRange, error) {
	bad := paramError(msgPorts)
	proto, nums, found := strings.Cut(s, "/")
	if !found || (proto != "tcp" && proto != "udp") {
		return model.PortRange{}, bad
	}
	fromS, toS, isRange := strings.Cut(nums, "-")
	from, ok := parsePortNumber(fromS)
	if !ok {
		return model.PortRange{}, bad
	}
	to := from
	if isRange {
		if to, ok = parsePortNumber(toS); !ok || from >= to {
			return model.PortRange{}, bad
		}
	}
	return model.PortRange{Protocol: model.Protocol(proto), From: from, To: to}, nil
}

// parsePortNumber reads decimal digits with no sign and no leading zero
// (except "0" itself), at most 65535.
func parsePortNumber(s string) (uint16, bool) {
	if s == "" || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(s, 10, 16)
	if err != nil {
		return 0, false
	}
	return uint16(n), true
}

// encodeCursor is the cursor that positions after k.
func encodeCursor(k model.PathKey) string {
	return base64.RawURLEncoding.EncodeToString([]byte(k.String()))
}

func decodeCursor(s string) (model.PathKey, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return model.PathKey{}, paramError(msgCursor)
	}
	k, err := model.ParsePathKey(string(b))
	if err != nil {
		return model.PathKey{}, paramError(msgCursor)
	}
	return k, nil
}

// encodeAnalysisCursor is the cursor that positions after analysis id.
func encodeAnalysisCursor(id model.AnalysisID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(int64(id), 10)))
}

func decodeAnalysisCursor(s string) (model.AnalysisID, error) {
	// Strict, so that an altered last character is not read as the original; it
	// still skips CR and LF, which are refused apart.
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil || strings.ContainsAny(s, "\r\n") {
		return 0, paramError(msgCursor)
	}
	id, ok := parseID(string(b))
	if !ok {
		return 0, paramError(msgCursor)
	}
	return id, nil
}

// parseDetailQuery parses the getPathDetail parameters source, destination
// and ports, all required, into the key they name.
func parseDetailQuery(raw string) (model.PathKey, error) {
	q, err := parseQuery(raw)
	if err != nil {
		return model.PathKey{}, err
	}
	var vals [3]string
	for i, name := range []string{"source", "destination", "ports"} {
		v, ok, err := single(q, name)
		if err != nil {
			return model.PathKey{}, err
		}
		if !ok {
			return model.PathKey{}, paramError("The " + name + " parameter is required.")
		}
		vals[i] = v
	}
	r, err := parsePorts(vals[2])
	if err != nil {
		return model.PathKey{}, err
	}
	return model.PathKey{Source: model.EndpointKey(vals[0]), Destination: model.EndpointKey(vals[1]), Ports: r}, nil
}
