# Deploying Suiro

There is no sign-in yet: whoever can reach the server can read its results. The chart's Ingress is off by default.

`make image` builds one image with every program. `deploy/helm/suiro` runs the server, git-collector and renderer from
it, with a bundled PostgreSQL unless `database.url` is set. The [lab runbook](../deploy/lab/README.md) installs it on the lab cluster.
