package awslab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// fakeAWS stands in for the AWS CLI: it logs every call and answers from
// FAKE_* variables. A call whose "service operation [--name]" contains
// FAKE_FAIL fails.
const fakeAWS = `#!/usr/bin/env bash
echo "$*" >>"$FAKE_LOG"
call="$1 $2"
name="" query="" expression=""
args=("$@")
for ((i = 0; i < ${#args[@]}; i++)); do
	case ${args[$i]} in
	--name) name=${args[$((i + 1))]} ;;
	--query) query=${args[$((i + 1))]} ;;
	--schedule-expression) expression=${args[$((i + 1))]} ;;
	esac
done
if [ -n "${FAKE_FAIL:-}" ] && [[ "$call $name" == *"$FAKE_FAIL"* ]]; then
	echo "An error occurred (AccessDenied)" >&2
	exit 254
fi
if [ -n "${FAKE_LEFT:-}" ] && [ "$call" = "$FAKE_LEFT" ]; then
	echo left-over-id
	exit 0
fi
case $call in
"sts get-caller-identity")
	echo "${FAKE_CALLER:-arn:aws:iam::000000000000:user/tester}"
	;;
"sts assume-role") printf 'key\tsecret\ttoken\n' ;;
"iam get-role") echo arn:aws:iam::000000000000:role/path/operator ;;
"cloudformation list-stacks")
	case $query in
	*"StackName=='suiro-lab-guard'"*) echo "${FAKE_GUARD-CREATE_COMPLETE}" ;;
	*"StackName=='suiro-lab'"*) echo "${FAKE_LAB:-}" ;;
	esac
	;;
"cloudformation describe-stacks")
	key=${query#*OutputKey==\'}
	echo "arn:aws:iam::000000000000:role/${key%%\'*}"
	;;
"cloudformation create-stack") echo stack-id ;;
"scheduler create-schedule")
	echo "$expression" >"$FAKE_STATE/$name"
	while [ $# -gt 1 ] && [ "$1" != --target ]; do shift; done
	# FAKE_TARGET_EDIT, a sed expression, makes the stored target differ from the one sent.
	printf '%s\n' "$2" | sed -e "${FAKE_TARGET_EDIT:-s/^//}" >"$FAKE_STATE/$name.target"
	;;
"scheduler get-schedule")
	target=$(cat "$FAKE_STATE/$name.target")
	arn=${target#*\"Arn\":\"}
	role=${target#*\"RoleArn\":\"}
	input=${target#*\"Input\":\"}
	input=${input%\"\}}
	printf '%s\t%s\t%s\t%s\t%s\n' "${FAKE_SCHEDULE_STATE:-ENABLED}" \
		"${FAKE_SCHEDULE_AT:-$(cat "$FAKE_STATE/$name")}" "${arn%%\"*}" "${role%%\"*}" "${input//\\\"/\"}"
	;;
"service-quotas get-service-quota") echo "${FAKE_QUOTA-32.0}" ;;
"ec2 describe-vpcs")
	case " $* " in
	*" --output text "*) echo "${FAKE_VPC-vpc-1}" ;;
	*) echo '{}' ;;
	esac
	;;
"eks list-clusters")
	case " $* " in
	*" --output text "*) echo "${FAKE_CLUSTER:-}" ;;
	*) echo '{}' ;;
	esac
	;;
"rds describe-db-instances")
	case " $* " in
	*Endpoint.Address*) echo database.example.internal ;;
	*" --output json "*) echo '{}' ;;
	esac
	;;
*)
	case " $* " in
	*" --output json "*) echo '{}' ;;
	esac
	;;
esac
`

// lab runs the scripts with fake tools first in PATH and no AWS configuration.
type lab struct {
	t         *testing.T
	bin, home string
	log       string
	env       []string
}

func newLab(t *testing.T, env ...string) *lab {
	t.Helper()
	dir := t.TempDir()
	l := &lab{t: t, bin: filepath.Join(dir, "bin"), home: filepath.Join(dir, "home"), log: filepath.Join(dir, "calls")}
	state := filepath.Join(dir, "state")
	for _, d := range []string{l.bin, l.home, state} {
		if err := os.Mkdir(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	l.tool("aws", fakeAWS)
	l.env = append([]string{
		"PATH=" + l.bin + ":/usr/bin:/bin",
		"HOME=" + l.home,
		"TMPDIR=" + dir,
		"AWS_CONFIG_FILE=/dev/null",
		"AWS_SHARED_CREDENTIALS_FILE=/dev/null",
		"FAKE_LOG=" + l.log,
		"FAKE_STATE=" + state,
		"SUIRO_LAB_CIDR=192.0.2.1/32",
	}, env...)
	return l
}

func (l *lab) tool(name, script string) {
	l.t.Helper()
	if err := os.WriteFile(filepath.Join(l.bin, name), []byte(script), 0o700); err != nil { //nolint:gosec // a test executable
		l.t.Fatal(err)
	}
}

// run executes a script and returns its combined output and exit code.
func (l *lab) run(stdin, script string, args ...string) (string, int) {
	l.t.Helper()
	// Reading the sources makes go test's cache notice when they change.
	for _, f := range []string{script, "lib.sh"} {
		if _, err := os.ReadFile(f); err != nil { //nolint:gosec // test input path
			l.t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(context.Background(), "./"+script, args...) //nolint:gosec // scripts of this folder
	cmd.Env = l.env
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		return string(out), exit.ExitCode()
	case err != nil:
		l.t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return string(out), 0
}

func (l *lab) calls() []string {
	l.t.Helper()
	data, err := os.ReadFile(l.log)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		l.t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(data), "\n"), "\n")
}

// indexes returns the positions of the calls that begin with prefix.
func indexes(calls []string, prefix string) []int {
	var at []int
	for i, c := range calls {
		if strings.HasPrefix(c, prefix) {
			at = append(at, i)
		}
	}
	return at
}

var scheduledAt = regexp.MustCompile(`at\(([^)]*)\)`)

func TestUpCreatesTheStackOnlyAfterBothSchedules(t *testing.T) {
	for _, stage := range []string{"network", "cluster"} {
		t.Run(stage, func(t *testing.T) {
			l := newLab(t)
			out, code := l.run("cluster\n", "up.sh", stage)
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			calls := l.calls()
			created := indexes(calls, "scheduler create-schedule")
			read := indexes(calls, "scheduler get-schedule")
			stack := indexes(calls, "cloudformation create-stack")
			if len(created) != 2 || len(read) != 2 || len(stack) != 1 {
				t.Fatalf("schedules created %d, read %d, stacks %d:\n%s", len(created), len(read), len(stack), strings.Join(calls, "\n"))
			}
			if created[1] >= read[0] || read[1] >= stack[0] {
				t.Errorf("wrong order:\n%s", strings.Join(calls, "\n"))
			}
			times := make([]time.Time, 2)
			for i, at := range created {
				if !strings.Contains(calls[at], `"Input":"{\"StackName\":\"suiro-lab\"}"`) {
					t.Errorf("schedule does not name the stack: %s", calls[at])
				}
				var err error
				if times[i], err = time.Parse("2006-01-02T15:04:05", scheduledAt.FindStringSubmatch(calls[at])[1]); err != nil {
					t.Fatal(err)
				}
			}
			if in := time.Until(times[0]); in < 6*time.Hour-time.Minute || in > 6*time.Hour {
				t.Errorf("first deletion in %v, want 6h", in)
			}
			if gap := times[1].Sub(times[0]); gap != time.Hour {
				t.Errorf("second attempt after %v, want 1h", gap)
			}
			for _, want := range []string{
				"--on-failure DELETE", "--timeout-in-minutes 40",
				"--role-arn arn:aws:iam::000000000000:role/CloudFormationRoleArn",
				"ParameterKey=Stage,ParameterValue=" + stage,
			} {
				if !strings.Contains(calls[stack[0]], want) {
					t.Errorf("create-stack lacks %q: %s", want, calls[stack[0]])
				}
			}
		})
	}
}

func TestUpGivesTheRoleARNWithItsPathToTheAccessEntry(t *testing.T) {
	l := newLab(t, "FAKE_CALLER=arn:aws:sts::000000000000:assumed-role/operator/session")
	if out, code := l.run("", "up.sh", "cluster", "--yes"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	stack := indexes(l.calls(), "cloudformation create-stack")
	want := "ParameterKey=PrincipalArn,ParameterValue=arn:aws:iam::000000000000:role/path/operator"
	if len(stack) != 1 || !strings.Contains(l.calls()[stack[0]], want) {
		t.Errorf("create-stack lacks %q:\n%s", want, strings.Join(l.calls(), "\n"))
	}
}

func TestUpOnlyPrintsTheQuotaForTheFreeStage(t *testing.T) {
	for _, env := range []string{"FAKE_QUOTA=5.0", "FAKE_FAIL=get-service-quota"} {
		out, code := newLab(t, env).run("", "up.sh", "network")
		if code != 0 || !strings.Contains(out, "vCPU quota") {
			t.Errorf("%s: exit %d:\n%s", env, code, out)
		}
	}
}

func TestUpCreatesNoStack(t *testing.T) {
	cases := []struct {
		name  string
		env   []string
		stdin string
		args  []string
	}{
		{name: "first schedule fails", env: []string{"FAKE_FAIL=create-schedule suiro-lab-delete-1"}},
		{name: "second schedule fails", env: []string{"FAKE_FAIL=create-schedule suiro-lab-delete-2"}},
		{name: "old schedule cannot be removed", env: []string{"FAKE_FAIL=delete-schedule"}},
		{name: "schedule cannot be read", env: []string{"FAKE_FAIL=get-schedule"}},
		{name: "schedule disabled", env: []string{"FAKE_SCHEDULE_STATE=DISABLED"}},
		{name: "schedule in the past", env: []string{"FAKE_SCHEDULE_AT=at(2000-01-01T00:00:00)"}},
		{name: "schedule targets another action", env: []string{"FAKE_TARGET_EDIT=s/deleteStack/updateStack/"}},
		{name: "schedule targets another stack", env: []string{"FAKE_TARGET_EDIT=s/suiro-lab/other/"}},
		{name: "schedule uses another role", env: []string{"FAKE_TARGET_EDIT=s/SchedulerRoleArn/Other/"}},
		{name: "quota too small", args: []string{"cluster", "--yes"}, env: []string{"FAKE_QUOTA=5.0"}},
		{name: "quota unreadable", args: []string{"cluster", "--yes"}, env: []string{"FAKE_FAIL=get-service-quota"}},
		{name: "quota empty", args: []string{"cluster", "--yes"}, env: []string{"FAKE_QUOTA=None"}},
		{name: "guard stack missing", env: []string{"FAKE_GUARD="}},
		{name: "guard stack broken", env: []string{"FAKE_GUARD=ROLLBACK_COMPLETE"}},
		{name: "caller is root", env: []string{"FAKE_CALLER=arn:aws:iam::000000000000:root"}},
		{name: "lab stack exists", env: []string{"FAKE_LAB=CREATE_COMPLETE"}},
		{name: "stacks cannot be listed", env: []string{"FAKE_FAIL=list-stacks"}},
		{name: "too many hours", args: []string{"network", "--hours", "9"}},
		{name: "no hours", args: []string{"network", "--hours", "0"}},
		{name: "not confirmed", args: []string{"cluster"}, stdin: "yes\n"},
		{name: "API server open to everyone", args: []string{"cluster", "--yes"}, env: []string{"SUIRO_LAB_CIDR=0.0.0.0/0"}},
		{name: "no API server range", args: []string{"cluster", "--yes"}, env: []string{"SUIRO_LAB_CIDR="}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := newLab(t, c.env...)
			args := c.args
			if args == nil {
				args = []string{"network"}
			}
			out, code := l.run(c.stdin, "up.sh", args...)
			if code == 0 {
				t.Errorf("exit 0:\n%s", out)
			}
			if strings.HasPrefix(c.name, "quota") && len(indexes(l.calls(), "scheduler ")) != 0 {
				t.Errorf("schedules were touched:\n%s", strings.Join(l.calls(), "\n"))
			}
			if got := indexes(l.calls(), "cloudformation create-stack"); len(got) != 0 {
				t.Errorf("create-stack was called:\n%s", strings.Join(l.calls(), "\n"))
			}
		})
	}
}

func TestDown(t *testing.T) {
	cases := []struct {
		name    string
		env     []string
		code    int
		removed int
	}{
		{name: "deleted", removed: 2},
		{name: "wait fails", env: []string{"FAKE_FAIL=cloudformation wait"}, code: 1},
		{name: "delete refused", env: []string{"FAKE_FAIL=delete-stack"}, code: 254},
		{name: "stack still there", env: []string{"FAKE_LAB=DELETE_FAILED"}, code: 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := newLab(t, append([]string{"FAKE_VPC="}, c.env...)...)
			out, code := l.run("", "down.sh")
			if code != c.code {
				t.Errorf("exit %d, want %d:\n%s", code, c.code, out)
			}
			if got := len(indexes(l.calls(), "scheduler delete-schedule")); got != c.removed {
				t.Errorf("%d schedules removed, want %d:\n%s", got, c.removed, strings.Join(l.calls(), "\n"))
			}
		})
	}
}

func TestCheck(t *testing.T) {
	cases := []struct {
		name string
		env  []string
		code int
	}{
		{name: "clean", env: []string{"FAKE_VPC="}},
		{name: "volume left", env: []string{"FAKE_VPC=", "FAKE_LEFT=ec2 describe-volumes"}, code: 1},
		{name: "schedule left", env: []string{"FAKE_VPC=", "FAKE_LEFT=scheduler list-schedules"}, code: 1},
		{name: "database left", env: []string{"FAKE_VPC=", "FAKE_LEFT=rds describe-db-instances"}, code: 1},
		{name: "load balancer left", env: []string{"FAKE_LEFT=elbv2 describe-load-balancers"}, code: 1},
		{name: "a listing fails", env: []string{"FAKE_VPC=", "FAKE_FAIL=describe-volumes"}, code: 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, code := newLab(t, c.env...).run("", "check.sh")
			if code != c.code {
				t.Errorf("exit %d, want %d:\n%s", code, c.code, out)
			}
		})
	}
}

func TestRecordNetworkStage(t *testing.T) {
	l := newLab(t)
	dir := filepath.Join(l.home, "recording")
	if out, code := l.run("", "record.sh", dir); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Errorf("mode %v, want 0700", info.Mode().Perm())
	}
	for _, name := range []string{"ec2-describe-subnets", "ec2-describe-network-acls", "rds-describe-db-instances", "eks-list-clusters"} {
		file, err := os.Stat(filepath.Join(dir, name+".json"))
		if err != nil {
			t.Error(err)
		} else if file.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v, want 0600", name, file.Mode().Perm())
		}
	}
	if got := indexes(l.calls(), "eks describe-cluster"); len(got) != 0 {
		t.Error("described a cluster that does not exist")
	}
}

const fakeRecordKubectl = `#!/usr/bin/env bash
case "$1 $2" in
"api-resources -o") echo cninodes.vpcresources.k8s.aws ;;
"get namespace") [ -n "${FAKE_NO_PROBE:-}" ] || echo namespace/suiro-lab-probe ;;
*) echo '{}' ;;
esac
`

func TestRecordWarnsWithoutTheProbeWorkloads(t *testing.T) {
	l := newLab(t, "FAKE_CLUSTER=suiro-lab", "FAKE_NO_PROBE=1")
	l.tool("kubectl", fakeRecordKubectl)
	out, code := l.run("", "record.sh", filepath.Join(l.home, "recording"))
	if code != 0 || !strings.Contains(out, "warning:") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestRecordCluster(t *testing.T) {
	l := newLab(t, "FAKE_CLUSTER=suiro-lab")
	l.tool("kubectl", fakeRecordKubectl)
	dir := filepath.Join(l.home, "recording")
	out, code := l.run("", "record.sh", dir)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if strings.Contains(out, "warning:") {
		t.Errorf("warned although the probe namespace exists:\n%s", out)
	}
	for _, name := range []string{"eks-describe-cluster", "kubernetes-pods", "kubernetes-daemonset-aws-node", "kubernetes-cninodes"} {
		if _, err := os.Stat(filepath.Join(dir, name+".json")); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "kubernetes-eniconfigs.json")); err == nil {
		t.Error("recorded a kind the cluster does not have")
	}
}

func TestRecordRefusesARepository(t *testing.T) {
	l := newLab(t)
	repo := filepath.Join(l.home, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(l.home, "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{repo, filepath.Join(repo, "a", "b"), link + "/new", l.home + "/new/../repo/x"} {
		out, code := l.run("", "record.sh", dir)
		if code == 0 {
			t.Errorf("%s accepted:\n%s", dir, out)
		}
	}
	if calls := l.calls(); calls != nil {
		t.Errorf("AWS was called: %v", calls)
	}
}

func TestLabStackHoldsTheGuardStack(t *testing.T) {
	for file, want := range map[string]string{
		"guard.yaml": "Export:\n      Name: suiro-lab-guard\n",
		"lab.yaml":   "!ImportValue suiro-lab-guard}",
	} {
		data, err := os.ReadFile(file) //nolint:gosec // a template of this folder
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), want) {
			t.Errorf("%s lacks %q", file, want)
		}
	}
}

func TestLabTemplateLeavesNothingBehind(t *testing.T) {
	data, err := os.ReadFile("lab.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var template struct {
		Resources map[string]struct {
			Type                string
			DeletionPolicy      string
			UpdateReplacePolicy string
		}
	}
	if err := yaml.Unmarshal(data, &template); err != nil {
		t.Fatal(err)
	}
	banned := regexp.MustCompile(`NatGateway|ElasticLoadBalancing|::EIP`)
	var databases []string
	for name, r := range template.Resources {
		if banned.MatchString(r.Type) {
			t.Errorf("%s: %s is not allowed", name, r.Type)
		}
		for _, p := range []string{r.DeletionPolicy, r.UpdateReplacePolicy} {
			if p != "" && p != "Delete" {
				t.Errorf("%s: policy %s keeps something after deletion", name, p)
			}
		}
		// A DB instance without a policy leaves a final snapshot.
		if r.Type == "AWS::RDS::DBInstance" {
			databases = append(databases, name)
			if r.DeletionPolicy != "Delete" || r.UpdateReplacePolicy != "Delete" {
				t.Errorf("%s: both policies must be Delete", name)
			}
		}
	}
	if !slices.Equal(databases, []string{"Database"}) {
		t.Errorf("database instances: %v", databases)
	}
}

// fakeKubectl has a client, a restricted source and two servers; the ports answer in different ways.
const fakeKubectl = `#!/usr/bin/env bash
case "$*" in
*"get deployments,daemonsets"*) echo daemonset.apps/client ;;
*"get nodes"*) printf 'node-1\tapp\nnode-2\tdata\nnode-3\tapp\n' ;;
*" wait "*) [ -z "${FAKE_NOT_READY:-}" ] || exit 1 ;;
*"get pods"*conditions*) printf 'client-x\tTrue\nstandalone-b\tFalse\nserver-app-q\t\n' ;;
*"get pods"*)
	if [ -n "${FAKE_PODS:-}" ]; then
		printf '%b' "$FAKE_PODS"
		exit 0
	fi
	printf 'client\tclient-x\t10.42.1.5\tnode-1\nbehind-service\tbehind-y\t10.42.2.9\tnode-2\n'
	printf 'egress-service-port\tegress-z\t10.42.3.7\tnode-1\n'
	;;
*"get service"*) echo 172.20.0.9 ;;
*" exec "*:8080*) ;;
*" exec "*:9090*) echo TIMEOUT >&2; exit 1 ;;
*" exec "*:7070*) echo REFUSED >&2; exit 1 ;;
*" exec "*) printf 'DNS: "no such host"\ncommand terminated\\\n' >&2; exit 1 ;;
esac
`

func TestProbeWritesOneMeasurementPerLine(t *testing.T) {
	l := newLab(t)
	l.tool("kubectl", fakeKubectl)
	l.tool("sleep", "#!/usr/bin/env bash\necho \"sleep $*\" >>\"$FAKE_LOG\"\n")
	dir := filepath.Join(l.home, "probe")
	out, code := l.run("", "probe.sh", dir)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	data, err := os.ReadFile(filepath.Join(dir, "probe.jsonl")) //nolint:gosec // written by the script under test
	if err != nil {
		t.Fatal(err)
	}
	got := map[int][]string{}
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		var m struct {
			Round, Port                                                               int
			Source, SourceGroup, Destination, DestinationIP, DestinationGroup, Result string
			Raw, Time                                                                 string
		}
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		if m.SourceGroup != "app" || m.Time == "" {
			t.Errorf("source group or time: %s", line)
		}
		if m.Result == "other" && !strings.Contains(m.Raw, `"no such host"`) {
			t.Errorf("raw text lost: %s", line)
		}
		got[m.Round] = append(got[m.Round], fmt.Sprintf("%s>%s %s %s:%d %s",
			m.Source, m.Destination, m.DestinationGroup, m.DestinationIP, m.Port, m.Result))
	}
	want := []string{
		"client>behind-service data 10.42.2.9:8080 open",
		"client>behind-service data 10.42.2.9:9090 timeout",
		"client>behind-service data 10.42.2.9:7070 refused",
		"client>behind-service-service  172.20.0.9:80 other",
		"client>database  database.example.internal:5432 other",
		"client>internet  1.1.1.1:443 other",
		"egress-service-port>behind-service data 10.42.2.9:8080 open",
		"egress-service-port>behind-service-service  172.20.0.9:80 other",
	}
	for round := 1; round <= 2; round++ {
		if !slices.Equal(got[round], want) {
			t.Errorf("round %d:\n%s\nwant:\n%s", round, strings.Join(got[round], "\n"), strings.Join(want, "\n"))
		}
	}
	if len(got) != 2 {
		t.Errorf("%d rounds, want 2", len(got))
	}
	if !slices.Contains(l.calls(), "sleep 30") {
		t.Errorf("no pause between the rounds: %v", l.calls())
	}
	// The one application source is at 10.42.1.5; the pod in 10.42.3.0/24 does not reach for the database.
	_, missing, _ := strings.Cut(out, "Planned placements that did not occur:")
	for text, listed := range map[string]bool{
		"application pod with an address in 10.42.1.0/24": false,
		"application pod with an address in 10.42.3.0/24": true,
		"application pod in zone b":                       true,
		"hostNetwork pod":                                 true,
	} {
		if strings.Contains(missing, text) != listed {
			t.Errorf("%q listed as missing: want %v:\n%s", text, listed, out)
		}
	}
}

func TestProbeCountsOnlyApplicationNodesAsPlacements(t *testing.T) {
	const host = `host-network\th\t10.42.1.4\tnode-1\n`
	cases := []struct {
		name, pods string
		missing    []string
	}{
		{
			name: "only the data node has the third subnet and zone b",
			pods: host + `client\ta\t10.42.1.5\tnode-1\nclient\tb\t10.42.3.5\tnode-2\nclient\tc\t10.42.2.5\tnode-2\n`,
			missing: []string{
				"application pod with an address in 10.42.3.0/24",
				"application pod in zone b",
			},
		},
		{
			name: "all on application nodes",
			pods: host + `client\ta\t10.42.1.5\tnode-1\nstandalone-a\tb\t10.42.3.5\tnode-1\nclient\tc\t10.42.2.5\tnode-3\n`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := newLab(t, "FAKE_PODS="+c.pods)
			l.tool("kubectl", fakeKubectl)
			l.tool("sleep", "#!/usr/bin/env bash\n")
			out, code := l.run("", "probe.sh", filepath.Join(l.home, "probe"))
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			_, listed, some := strings.Cut(out, "Planned placements that did not occur:\n")
			if all := strings.Contains(out, "All planned placements occurred."); all != (c.missing == nil) || some == all {
				t.Fatalf("summary:\n%s", out)
			}
			var got []string
			for _, line := range strings.Split(strings.TrimSpace(listed), "\n") {
				if line != "" {
					got = append(got, strings.TrimSpace(line))
				}
			}
			if !slices.Equal(got, c.missing) {
				t.Errorf("missing %q, want %q", got, c.missing)
			}
		})
	}
}

func TestProbeNamesThePodsThatAreNotReady(t *testing.T) {
	l := newLab(t, "FAKE_NOT_READY=1")
	l.tool("kubectl", fakeKubectl)
	out, code := l.run("", "probe.sh", filepath.Join(l.home, "probe"))
	if code == 0 {
		t.Fatalf("exit 0:\n%s", out)
	}
	for _, want := range []string{"pods not ready: standalone-b server-app-q\n", "kubectl delete namespace suiro-lab-probe"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
}
