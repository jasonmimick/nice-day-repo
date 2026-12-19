// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"errors"
	"regexp"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/policy"
)

// OrgInput describes a new org.
type OrgInput struct {
	Slug   string
	Name   string
	Region string // us or eu
	Plan   string // free (default), team, enterprise
}

var orgSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)

// ErrInvalid is returned for input that fails validation (422).
var ErrInvalid = errors.New("store: invalid input")

// Bootstrap creates the org whose id is tx.Org(): the orgs row, the org default
// policy (the OSS defaults) and the audit chain head. The caller generates the
// id with NewOrgID, puts it in the context with tenant.WithOrg and runs this
// inside InTenant, then records the creation with audit.Appender in the same
// transaction. A taken slug returns ErrConflict.
func Bootstrap(ctx context.Context, tx Tx, in OrgInput) error {
	org := tx.Org()
	if org == "" {
		return errors.New("store: Bootstrap needs a tenant transaction")
	}
	if !orgSlug.MatchString(in.Slug) || in.Name == "" || len(in.Name) > 200 ||
		(in.Region != "us" && in.Region != "eu") {
		return ErrInvalid
	}
	if in.Plan == "" {
		in.Plan = "free"
	}
	if in.Plan != "free" && in.Plan != "team" && in.Plan != "enterprise" {
		return ErrInvalid
	}
	if _, err := tx.Exec(ctx, `INSERT INTO orgs (id, slug, name, region, plan) VALUES ($1, $2, $3, $4, $5)`,
		string(org), in.Slug, in.Name, in.Region, in.Plan); err != nil {
		return err
	}
	p := policy.Default()
	if _, err := tx.Exec(ctx, `INSERT INTO org_policies (org_id, mode, worktree_idle_hours, temp_idle_hours,
		branch_idle_hours, junk_idle_hours, lot_days) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		string(org), p.Mode, p.WorktreeIdleHours, p.TempIdleHours, p.BranchIdleHours, p.JunkIdleHours, p.LotDays); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO audit_heads (org_id) VALUES ($1)`, string(org))
	return err
}
