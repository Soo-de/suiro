# CLI

`make build` writes the CLI to `bin/suiro`.

## Server commands

The server commands ask `http://localhost:8080` unless `--server` or `SUIRO_SERVER_URL` names another server. In a
cluster the chart exposes the server only through its Ingress, which is off by default because there is no login yet;
without it, port-forward the server to 8080 first. No credentials are sent yet.

```sh
bin/suiro environments
bin/suiro summary --environment lab
bin/suiro paths --environment lab --namespace payments
bin/suiro explain --environment lab --path "<a row's key from suiro paths>"
bin/suiro analyses --environment lab --limit 20
```

## Local mode

Local mode analyzes in process: `bin/suiro analyze --bundle bin/bundles/<scenario>.json` (`make bundles` writes the
bundles) or `bin/suiro analyze --dir <folder> --registrations <folder>`. It is a test and output tool that knows no rule
set or before side, and a cluster profile only from `--profile` or, with `--dir`, from the environment's registration,
which is used instead.

## Output and exit codes

Every command explains itself with `-h`; the commands that print results print JSON with `--format json`.

Exit codes: 0 clean; 1 a new finding of a block-mode rule fails; 2 usage error or no result; 3 partial or failed,
never clean; 4 pending (the environment has no analysis yet).
