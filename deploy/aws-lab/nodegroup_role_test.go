package awslab

import (
	"strings"
	"testing"
)

const (
	getNodegroupRole    = "iam get-role --role-name AWSServiceRoleForAmazonEKSNodegroup"
	createNodegroupRole = "aws iam create-service-linked-role --aws-service-name eks-nodegroup.amazonaws.com"
)

// newRoleLab answers the lookup of the node group role with the IAM error
// code, or finds the role when the code is empty.
func newRoleLab(t *testing.T, code string) *lab {
	t.Helper()
	l := newLab(t, "FAKE_ROLE_ERROR="+code)
	l.tool("fake-aws", fakeAWS)
	l.tool("aws", `#!/usr/bin/env bash
if [ -n "$FAKE_ROLE_ERROR" ] && [[ "$*" == "`+getNodegroupRole+`"* ]]; then
	echo "$*" >>"$FAKE_LOG"
	echo "An error occurred ($FAKE_ROLE_ERROR) when calling the GetRole operation" >&2
	exit 254
fi
exec fake-aws "$@"
`)
	return l
}

func TestUpNeedsTheNodegroupRole(t *testing.T) {
	cases := []struct {
		name, stage, lookup string
		created             bool
		says                string
	}{
		{name: "present", stage: "cluster", created: true},
		{name: "missing", stage: "cluster", lookup: "NoSuchEntity", says: createNodegroupRole},
		{name: "lookup refused", stage: "cluster", lookup: "AccessDenied", created: true, says: createNodegroupRole},
		{name: "no node groups", stage: "network", lookup: "NoSuchEntity", created: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := newRoleLab(t, c.lookup)
			out, code := l.run("", "up.sh", c.stage, "--yes")
			calls := l.calls()
			if (code == 0) != c.created || (len(indexes(calls, "cloudformation create-stack")) == 1) != c.created {
				t.Errorf("exit %d, want a stack: %v\n%s", code, c.created, out)
			}
			if !c.created && len(indexes(calls, "scheduler ")) != 0 {
				t.Errorf("schedules were touched:\n%s", strings.Join(calls, "\n"))
			}
			if c.says == "" && strings.Contains(out, createNodegroupRole) {
				t.Errorf("unexpected hint:\n%s", out)
			}
			if !strings.Contains(out, c.says) {
				t.Errorf("output lacks %q:\n%s", c.says, out)
			}
			if looked := len(indexes(calls, getNodegroupRole)) != 0; looked != (c.stage == "cluster") {
				t.Errorf("role looked up: %v", looked)
			}
		})
	}
}
