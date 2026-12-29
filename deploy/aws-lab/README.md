# AWS lab

A small, short-lived AWS environment and the tools to record it: the raw read-only API answers of its network, and
connections measured between its pods, a database and the internet. Defaults: region `eu-central-1`
(`SUIRO_LAB_REGION` overrides it), names prefixed `suiro-lab`.

| Stack | Template | Contents | Lifetime |
|---|---|---|---|
| `suiro-lab-guard` | `guard.yaml` | Roles for scheduled deletion, stack creation and recording; monthly budget | stays; free |
| `suiro-lab` | `lab.yaml` | Everything else | hours |

Stage `network` of the lab stack is free: the VPC, its subnets, route tables, network ACLs, security groups and the
database subnet group. Stage `cluster` adds EKS, three nodes and PostgreSQL.

## Cost

Stage `cluster`, `eu-central-1`, approximate:

| Part | USD per hour |
|---|---|
| EKS control plane | 0.10 |
| 3 x t3.small, 0.024 each | 0.072 |
| 3 x public IPv4 address, 0.005 each | 0.015 |
| db.t4g.micro | 0.019 |
| Disks: 3 x 20 GB for the nodes, 20 GB for the database, both gp3 | 0.012 |
| **Total** | **about 0.22** |

Left running for a month that is about 160 USD.

## What the environment blocks

| Where | Rule |
|---|---|
| Node subnet b (`10.42.2.0/24`), network ACL | denies inbound TCP 7070 |
| Database subnet b (`10.42.12.0/24`), network ACL | accepts 5432 from the VPC; replies leave only to `10.42.1.0/24` |
| Security group of the data nodes | accepts TCP 8080 from the application nodes, nothing else from them |
| Security group of the application nodes | accepts TCP from the application nodes only |
| Security group of the database | accepts TCP 5432 from the application nodes |
| NetworkPolicy `restricted`, `behind-service`, `standalone-a` | accept TCP 8080 only |
| NetworkPolicy `egress-container-port` | the pod sends only to `behind-service` on 8080, the container port |
| NetworkPolicy `egress-service-port` | the pod sends only to `behind-service` on 80, the Service port |

A connection from the data nodes to a pod on an application node is therefore expected to time out.

The database runs in zone b. A client in `10.42.2.0/24` therefore gets its request through and loses the reply. So does
a pod in zone a whose address comes from the third subnet, `10.42.3.0/24`. The VPC CNI keeps a spare network interface
attached from the start (`WARM_ENI_TARGET=1`) and may take it from that subnet, so which of the two addresses a pod in
zone a gets is chance. The `host-network` pod on the zone a node always has an address in `10.42.1.0/24` and is the
control that must get through. `SUIRO_LAB_THIRD_SUBNET=false` leaves the third subnet out.

`client` and `server-app` run on every application node, so each of those nodes has a client and a server for the
same-node case.

`standalone-a` and `standalone-b` share a node and everything before the last hyphen of their names. The VPC CNI gives
such pods one set of rules, so the policy that selects only `standalone-a` may show on `standalone-b` too.

## Commands

You need the AWS CLI version 2 signed in as an IAM user or role (not the root user) with administrator rights, and
`kubectl` for the cluster stage.

The cluster stage needs a quota of at least 6 vCPUs for "Running On-Demand Standard (A, C, D, H, I, M, R, T, Z)
instances" (`L-1216C47A`); the default of a new account can be 5. `up.sh` reads it and refuses below 6 or when it cannot be
read; other running instances count against it too. Request an increase in Service Quotas, EC2, in the lab region.

Once, the guard stack:

```sh
aws cloudformation deploy --region eu-central-1 --stack-name suiro-lab-guard \
  --template-file deploy/aws-lab/guard.yaml --capabilities CAPABILITY_NAMED_IAM \
  --parameter-overrides AlarmEmail=<address> MonthlyBudgetUSD=5
```

Once per account, for the cluster stage: EKS managed node groups use the service-linked role
`AWSServiceRoleForAmazonEKSNodegroup`. EKS normally creates it with the first node group, but the first opening of this
lab on an account without it failed: no node group was created and the stack deleted itself. Create it beforehand, as
an administrator (CloudShell will do):

```sh
aws iam create-service-linked-role --aws-service-name eks-nodegroup.amazonaws.com
```

The command returns an error when the role already exists; then there is nothing to do. The role stays when the lab is
deleted. `up.sh cluster` looks the role up and stops before creating anything when it is missing. A caller who may not
look it up gets a warning instead; to give such a caller the check, allow `iam:GetRole` on that one role,
`arn:aws:iam::<account>:role/aws-service-role/eks-nodegroup.amazonaws.com/AWSServiceRoleForAmazonEKSNodegroup`.

First run, free: create the network stage for one hour and leave it. An hour later the stack must be gone. This
shows that scheduled deletion works in your account before anything costs money.

```sh
deploy/aws-lab/up.sh network --hours 1
```

A session with the cluster:

```sh
export SUIRO_LAB_CIDR=<your public IP>/32   # the only range that reaches the public API server endpoint
deploy/aws-lab/up.sh cluster --hours 4      # default 6, at most 8; asks for confirmation (--yes skips it)
deploy/aws-lab/probe.sh                     # deploys manifests/ and measures
deploy/aws-lab/record.sh                    # raw API answers and cluster objects, with the probe workloads
deploy/aws-lab/down.sh                      # deletes now and lists what is left
```

`up.sh` refuses while the lab stack exists: run `down.sh` before changing from one stage to the other.

`record.sh` and `probe.sh` write to a new folder under `~/suiro-aws-recordings`, or to the folder given as argument.
The answers contain the account ID, so a folder inside a git repository is refused. `record.sh` also works for stage
`network`, and warns when the cluster has no probe workloads.

`probe.sh` writes `probe.jsonl`, one line per attempt, with the result `open`, `timeout`, `refused` or `other` and the
raw message; it compares nothing with expectations. It measures everything twice, the second round at least 30 seconds
after the first, because a new pod is open until its policies are programmed; `round` says which is which. At the end it
lists the planned placements that did not occur. If a pod does not become ready, it names those pods; delete the
namespace `suiro-lab-probe` and run it again.

## Safeguards

| Safeguard | Does | Does not |
|---|---|---|
| Two one-time schedules, at the deadline and an hour later | delete the lab stack without anything running on your machine; `up.sh` creates no stack before both are read back | tell you whether the deletion succeeded; cover a stack created without `up.sh` |
| `--on-failure DELETE` and a 40 minute creation timeout | remove a stack that does not come up | help when that deletion fails; the schedules then try again |
| `down.sh` | keeps the schedules until the stack is gone | remove resources made outside the stack |
| `check.sh` | lists what of the lab is left and exits 1 | delete anything |
| Export of `suiro-lab-guard`, imported by the lab stack | makes CloudFormation refuse to delete the guard stack while the lab stack exists | protect the roles, schedules or budget from being changed or deleted one by one |
| Monthly budget | mails once each when the month's cost, before credits, passes 100, 200, 400 and 1000 percent of the amount | stop or delete anything; a mail can be many hours late |

The schedule is the safeguard; the budget only reports. Both work on the stack: do not create resources in the lab by
hand, and no `LoadBalancer` Services or persistent volumes in the cluster. Those are not part of the stack, keep
costing and can block its deletion.

## Checks by hand

After every session, and after the deadline of a session you did not end yourself:

1. `deploy/aws-lab/check.sh` exits 0.
2. In the console, in the lab region: CloudFormation shows no `suiro-lab` stack (a `DELETE_FAILED` one still costs
   money), EC2 no running instance, RDS no database, EKS no cluster.
3. A day later, Billing shows no further cost. View it without credits.
