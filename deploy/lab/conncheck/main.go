// Command conncheck measures real pod-to-pod connectivity in the lab and
// compares it with the verdicts Suiro holds for the same workloads.
//
// It reads the environment's baseline analysis from the server, finds the
// running pods with kubectl, and for every ordered pair of workloads and every
// declared TCP container port runs `agnhost connect` from one pod of the
// source to every pod of the destination. It prints a Markdown table and exits
// 0 when the run completes, differences included, and 1 on any error.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
)

const httpTimeout = 10 * time.Second

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "conncheck:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("conncheck", flag.ContinueOnError)
	server := fs.String("server", "http://localhost:8080", "Suiro server URL")
	environment := fs.String("environment", "lab", "environment to check")
	probeTimeout := fs.Duration("timeout", 2*time.Second, "timeout of one connection attempt")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx := context.Background()
	c := &client{base: strings.TrimRight(*server, "/"), http: &http.Client{}}

	var envs api.EnvironmentList
	if err := c.get(ctx, "/api/v1/environments", &envs); err != nil {
		return err
	}
	var env *api.Environment
	for i := range envs.Items {
		if envs.Items[i].Name == *environment {
			env = &envs.Items[i]
		}
	}
	if env == nil {
		return fmt.Errorf("environment %q is not registered", *environment)
	}
	if env.Baseline == nil {
		return fmt.Errorf("environment %q has no baseline analysis yet", *environment)
	}
	id := int64(env.Baseline.ID)

	var summary api.AnalysisSummary
	if err := c.get(ctx, fmt.Sprintf("/api/v1/analyses/%d", id), &summary); err != nil {
		return err
	}
	var sources api.SourceList
	if err := c.get(ctx, "/api/v1/environments/"+url.PathEscape(*environment)+"/sources", &sources); err != nil {
		return err
	}

	if err := baselineRevisions(sources.Items, summary.Inputs); err != nil {
		return err
	}

	podJSON, err := kubectl(ctx, "get", "pods", "-A", "-o", "json")
	if err != nil {
		return err
	}
	pods, err := parsePods([]byte(podJSON))
	if err != nil {
		return err
	}
	workloads := workloadsOf(summary.Endpoints)
	rows := planRows(workloads, pods)
	var notRunning []workload
	for _, w := range workloads {
		if len(podsOf(w, pods)) == 0 {
			notRunning = append(notRunning, w)
		}
	}

	for i := range rows {
		if err := fill(ctx, c, id, *probeTimeout, pods, &rows[i]); err != nil {
			return err
		}
	}
	return writeReport(out, header{
		Environment:   *environment,
		Baseline:      *env.Baseline,
		LatestAttempt: env.LatestAttempt,
		Profile:       summary.Profile,
		Sources:       sources.Items,
		Timeout:       *probeTimeout,
		NotRunning:    notRunning,
	}, rows)
}

// baselineRevisions sets each source's revision to the one the baseline
// analyzed; the server's current revision may be newer.
func baselineRevisions(sources []api.RegisteredSource, inputs []model.SnapshotRef) error {
	analyzed := map[model.SourceID]string{}
	for _, in := range inputs {
		if in.Key.PullRequest == 0 && in.Revision != "" {
			analyzed[in.Key.Source] = in.Revision
		}
	}
	for i := range sources {
		rev, ok := analyzed[sources[i].ID]
		if !ok {
			return fmt.Errorf("registered source %s has no input in the baseline analysis", sources[i].ID)
		}
		sources[i].Revision = rev
	}
	return nil
}

// fill sets the row's verdict from Suiro and its measurement from probes.
func fill(ctx context.Context, c *client, id int64, timeout time.Duration, pods []pod, r *row) error {
	q := url.Values{}
	q.Set("source", string(r.Source.Key))
	q.Set("destination", string(r.Destination.Key))
	q.Set("ports", fmt.Sprintf("tcp/%d", r.Port.Number))
	var paths api.PathList
	if err := c.get(ctx, fmt.Sprintf("/api/v1/analyses/%d/paths?%s", id, q.Encode()), &paths); err != nil {
		return err
	}
	if len(paths.Items) > 0 {
		r.Verdict = paths.Items[0].Verdict
		r.Reasons = paths.Items[0].Reasons
	}
	if r.Measured == none {
		return nil
	}
	from := podsOf(r.Source, pods)
	var outcomes []outcome
	for _, dst := range podsOf(r.Destination, pods) {
		outcomes = append(outcomes, probe(ctx, from[0], dst.IP, r.Port.Number, timeout))
	}
	r.Measured = measure(outcomes)
	return nil
}

// probe runs agnhost connect inside the source pod.
func probe(ctx context.Context, from pod, ip string, p uint16, timeout time.Duration) outcome {
	target := fmt.Sprintf("%s:%d", ip, p)
	// The pod and address come from the cluster's own pod list, not from user input.
	cmd := exec.CommandContext(ctx, "kubectl", "exec", "-n", from.Namespace, from.Name, "--", //nolint:gosec // fixed program, arguments are not shell-interpreted
		"/agnhost", "connect", target, fmt.Sprintf("--timeout=%s", timeout))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	return classify(err, stderr.String())
}

func kubectl(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "kubectl", args...) //nolint:gosec // fixed program, arguments are fixed by the caller
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("kubectl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

type client struct {
	base string
	http *http.Client
}

func (c *client) get(ctx context.Context, path string, into any) error {
	ctx, cancel := context.WithTimeout(ctx, httpTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}
	defer resp.Body.Close() //nolint:errcheck // read-only body
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", path, resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}
	return nil
}
