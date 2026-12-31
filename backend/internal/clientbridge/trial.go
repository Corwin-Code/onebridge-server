package clientbridge

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/google/uuid"
)

type TrialGrant struct {
	ID    string `json:"grant_id"`
	Units string `json:"granted_units"`
}

func (s *Store) GrantTrial(ctx context.Context, user int64, campaign, op string) (TrialGrant, error) {
	var out TrialGrant
	if err := checkIdempotency(op); err != nil {
		return out, err
	}
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		if err := lockUser(ctx, tx, user); err != nil {
			return err
		}
		var prior string
		err := tx.QueryRowContext(ctx, "SELECT id,grant_units::text,campaign_id FROM ob_trial_grants WHERE user_id=$1 AND idempotency_key=$2", user, op).Scan(&out.ID, &out.Units, &prior)
		if err == nil {
			if prior != campaign {
				return fault(409, "idempotency_conflict")
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var budget sql.NullInt64
		var amount int64
		err = tx.QueryRowContext(ctx, `SELECT c.daily_budget_units,c.grant_units FROM ob_trial_campaigns c JOIN ob_trial_eligibility e ON c.id=e.campaign_id
          WHERE c.id=$1 AND e.user_id=$2 AND c.enabled AND now()>=c.starts_at AND now()<c.ends_at FOR UPDATE OF c`, campaign, user).Scan(&budget, &amount)
		if errors.Is(err, sql.ErrNoRows) {
			return fault(403, "trial_ineligible")
		}
		if err != nil {
			return err
		}
		out, err = grantFrom(ctx, tx, user, campaign, op, budget, amount)
		return err
	})
	return out, err
}

// grantFrom credits one grant of a campaign to an account the caller found
// eligible. The caller holds the lock on the account and on the campaign: the
// campaign's lock is what keeps the day's grants within its budget. A campaign
// without a budget has no daily limit.
func grantFrom(ctx context.Context, tx *sql.Tx, user int64, campaign, op string, budget sql.NullInt64, amount int64) (TrialGrant, error) {
	var out TrialGrant
	var already, within, legacy bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM ob_trial_grants WHERE campaign_id=$1 AND user_id=$2),
          $3::bigint IS NULL OR COALESCE((SELECT sum(grant_units) FROM ob_trial_grants WHERE campaign_id=$1 AND granted_at>=date_trunc('day',now(),'Asia/Singapore')),0)+$4::bigint <= $3::bigint,
          (EXISTS(SELECT 1 FROM users WHERE id=$2 AND (balance<>0 OR frozen_balance<>0)) OR EXISTS(SELECT 1 FROM ob_legacy_credit_seen WHERE user_id=$2))`, campaign, user, budget, amount).Scan(&already, &within, &legacy)
	if err != nil {
		return out, err
	}
	if already {
		return out, fault(409, "trial_already_claimed")
	}
	if legacy {
		return out, fault(403, "legacy_balance_requires_review")
	}
	if !within {
		return out, fault(429, "trial_budget_exhausted")
	}
	if e := enroll(ctx, tx, user); e != nil {
		return out, e
	}
	out = TrialGrant{uuid.NewString(), strconv.FormatInt(amount, 10)}
	_, err = tx.ExecContext(ctx, "INSERT INTO ob_trial_grants(id,user_id,campaign_id,idempotency_key,grant_units) VALUES($1,$2,$3,$4,$5)", out.ID, user, campaign, op, amount)
	if err != nil {
		return out, err
	}
	_, err = credit(ctx, tx, user, "trial", "trial/"+out.ID, 0, amount)
	return out, err
}

// TrialAvailable reports a campaign the account is listed for and has yet to
// claim. A sign-up campaign has no list and nothing to claim: its grant is
// credited without the account asking.
func (s *Store) TrialAvailable(ctx context.Context, user int64) (bool, error) {
	var active bool
	e := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM ob_trial_campaigns c JOIN ob_trial_eligibility x ON x.campaign_id=c.id WHERE x.user_id=$1 AND c.enabled AND now()>=c.starts_at AND now()<c.ends_at
 AND NOT EXISTS(SELECT 1 FROM ob_trial_grants g WHERE g.user_id=x.user_id AND g.campaign_id=c.id))`, user).Scan(&active)
	return active, e
}
