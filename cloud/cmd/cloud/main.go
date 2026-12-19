// SPDX-License-Identifier: Apache-2.0

// Command cloud is the Nice Day Cloud control plane. One binary, several roles
// (D-09):
//
//	cloud api        console API, auth, SCIM, webhooks, static console (NICEDAY_WEB_DIR)
//	cloud ingest     OSS node protocol: /v1/policy, /v1/report, /v1/nodes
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
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
)

var version = "dev"

const usage = `usage: cloud <api|ingest|worker|retention|migrate up|migrate status|all|version> [--web-dir DIR]`

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level()}))
	slog.SetDefault(log)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, log); err != nil {
		fmt.Fprintln(os.Stderr, "cloud:", err)
		os.Exit(1)
	}
}

func level() slog.Level {
	if os.Getenv("NICEDAY_DEBUG") != "" {
		return slog.LevelDebug
	}
	return slog.LevelInfo
}

func run(ctx context.Context, args []string, getenv func(string) string, log *slog.Logger) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	cfg := loadConfig(getenv)
	switch args[0] {
	case "version", "--version":
		fmt.Println("niceday-cloud", version)
		return nil
	case "migrate":
		if len(args) != 2 || (args[1] != "up" && args[1] != "status") {
			return errors.New("usage: cloud migrate up|status")
		}
		return runMigrate(ctx, cfg, args[1], log)
	case "api", "ingest", "worker", "all":
		fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
		fs.StringVar(&cfg.WebDir, "web-dir", cfg.WebDir, "console build to serve (NICEDAY_WEB_DIR)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New(usage)
		}
		return serve(ctx, cfg, args[0], log)
	case "retention":
		return runRetention(ctx, cfg, log)
	}
	return errors.New(usage)
}
