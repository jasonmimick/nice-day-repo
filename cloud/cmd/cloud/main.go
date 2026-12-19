// SPDX-License-Identifier: Apache-2.0

// Command cloud is the Nice Day Cloud control plane. One binary, several roles
// (D-09):
//
//	cloud api      console API, auth, SCIM, webhooks, static console (--web-dir)
//	cloud ingest   OSS node protocol: /v1/policy, /v1/report, /v1/nodes
//	cloud worker     outbox: audit export, SIEM, billing usage, partitions
//	cloud retention  delete expired audit rows (own DB login, niceday_retention)
//	cloud migrate    up | status (owner login; also creates the login roles)
//	cloud all        api + ingest + worker in one process (docker compose only)
//	cloud version
//
// Configuration is environment variables that name resources, never secret
// values; the full list is the container contract in docs/CLOUD.md. Owner: builder A.
package main

import (
	"errors"
	"fmt"
	"os"
)

var version = "dev"

const usage = `usage: cloud <api|ingest|worker|migrate|version>`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "cloud:", err)
		os.Exit(1)
	}
}

var errNotBuilt = errors.New("not built yet; see docs/PLAN.md")

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "api", "ingest", "worker", "migrate":
		return fmt.Errorf("%s: %w", args[0], errNotBuilt)
	case "version", "--version":
		fmt.Println("niceday-cloud", version)
		return nil
	default:
		return errors.New(usage)
	}
}
