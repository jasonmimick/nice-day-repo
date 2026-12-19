# Nice Day Cloud

The enterprise edition of [Nice Day Repo](../README.md): a hosted or self-managed
fleet console for `niceday` nodes, with SSO, SCIM, roles, per-fleet policy, an
immutable audit log, and SIEM export.

It speaks the same node protocol as `niceday serve`. Any OSS node joins by changing
`--server` and `NICEDAY_TOKEN`; the node binary does not change, and it still decides
everything locally. The server can never send paths or patterns to a node, and a
node tows only if policy says so **and** it was started with `--allow-tow`.

> Status: design and scaffold. The contracts are in place; the builds are in
> progress. See [docs/PLAN.md](docs/PLAN.md).

## Open core

| | OSS CLI (`niceday`) | Nice Day Cloud (`cloud/`) |
|---|---|---|
| Scan, tow, release, crush, MCP, claims | yes | runs on your nodes, unchanged |
| Fleet server | one process, JSON state, one admin token | multi-tenant Postgres, HA, SSO, SCIM, roles, API keys |
| Policy | one global policy | org default + per-fleet override + kill switch |
| Audit | `audit.jsonl` on disk | hash-chained, append-only, export to S3/GCS/Blob, SIEM webhook |
| Run it | `niceday serve` | hosted at niceday.cloud, or self-managed with one click |

Both are Apache-2.0 (see [docs/DECISIONS.md](docs/DECISIONS.md), D-21). The paid
product is the hosted service and support, not hidden code.

## Install

No tools needed beyond a browser: CloudFormation "Launch Stack" on AWS, "Deploy to
Azure", Cloud Shell on Google Cloud, or `docker compose up` to try it locally.
Terraform is there for teams that want it. See [INSTALL.md](INSTALL.md).

## Docs

| Doc | What |
|---|---|
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | Scope, tenancy, auth, RBAC, data model, policy, metrics, audit, billing, security, SOC 2, residency |
| [docs/CLOUD.md](docs/CLOUD.md) | AWS reference deployment, GCP and Azure, one-click installs, cloud abstraction |
| [docs/DECISIONS.md](docs/DECISIONS.md) | Decisions, options and tradeoffs, license |
| [docs/PLAN.md](docs/PLAN.md) | Work split, file ownership, contracts, milestones, acceptance tests |
| [api/openapi.yaml](api/openapi.yaml) | HTTP contract |
| [AGENTS.md](AGENTS.md) | Rules for agents working here |

## Develop

Go 1.24, standard library first.

```sh
make test          # go test -race ./...
make lint          # gofmt, go vet, staticcheck/govulncheck if installed
make build         # bin/cloud
make db-check      # schema + tenant-isolation checks; needs NICEDAY_TEST_PG
make tf-validate validate-deploy
```
