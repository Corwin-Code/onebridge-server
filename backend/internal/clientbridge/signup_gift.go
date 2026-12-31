package clientbridge

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
)

// SignupGiftUnits is what the sign-up campaign credits one account.
const SignupGiftUnits = 5 * UnitsPerYuan

// MaxSignupDailyBudget is the largest daily budget the console can set. It is
// there to catch a slipped digit, not to state how much may be given away.
const MaxSignupDailyBudget = 100_000 * UnitsPerYuan

// signupCampaign is the id the console gives the one sign-up campaign.
const signupCampaign = "signup"

type GiftCount struct {
	Accounts int64  `json:"accounts"`
	Units    string `json:"units"`
}

// SignupGift is the sign-up campaign as the console operator sees it. Since is
// when it was last switched on: accounts created from then on get the gift. A
// nil DailyBudget is no daily limit.
type SignupGift struct {
	Enabled     bool       `json:"enabled"`
	Units       string     `json:"grant_units"`
	DailyBudget *string    `json:"daily_budget_units"`
	Since       *time.Time `json:"since"`
	Today       GiftCount  `json:"granted_today"`
	Total       GiftCount  `json:"granted_total"`
}

// SignupGiftChange is one save from the console. The expected fields state what
// the operator was looking at.
type SignupGiftChange struct {
	Enabled         *bool   `json:"enabled"`
	DailyBudget     *string `json:"daily_budget_units"`
	ExpectedEnabled *bool   `json:"expected_enabled"`
	ExpectedBudget  *string `json:"expected_daily_budget_units"`
}

type signupQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readSignupGift(ctx context.Context, q signupQuerier) (SignupGift, error) {
	out := SignupGift{Units: strconv.FormatInt(SignupGiftUnits, 10), Today: GiftCount{Units: "0"}, Total: GiftCount{Units: "0"}}
	var budget sql.NullString
	var since time.Time
	err := q.QueryRowContext(ctx, `SELECT c.enabled,c.grant_units::text,c.daily_budget_units::text,c.starts_at,
          count(g.id) FILTER (WHERE g.granted_at>=date_trunc('day',now(),'Asia/Singapore')),
          COALESCE(sum(g.grant_units) FILTER (WHERE g.granted_at>=date_trunc('day',now(),'Asia/Singapore')),0)::text,
          count(g.id),COALESCE(sum(g.grant_units),0)::text
        FROM ob_trial_campaigns c LEFT JOIN ob_trial_grants g ON g.campaign_id=c.id WHERE c.signup GROUP BY c.id`).
		Scan(&out.Enabled, &out.Units, &budget, &since, &out.Today.Accounts, &out.Today.Units, &out.Total.Accounts, &out.Total.Units)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if budget.Valid {
		out.DailyBudget = &budget.String
	}
	if out.Enabled {
		since = since.UTC()
		out.Since = &since
	}
	return out, nil
}

// SignupGift reads the sign-up campaign. Before the first save there is none,
// which reads as switched off.
func (s *Store) SignupGift(ctx context.Context) (SignupGift, error) {
	return readSignupGift(ctx, s.db)
}

// A budget travels as a decimal string of units, or as null for no limit.
func budgetUnits(raw *string) (sql.NullInt64, bool) {
	if raw == nil {
		return sql.NullInt64{}, true
	}
	n, err := strconv.ParseInt(*raw, 10, 64)
	if err != nil || n < 0 || strconv.FormatInt(n, 10) != *raw {
		return sql.NullInt64{}, false
	}
	return sql.NullInt64{Int64: n, Valid: true}, true
}

// SetSignupGift switches the sign-up campaign and sets its daily budget.
// Switching it on starts it anew: only accounts created from that moment on
// are eligible, so one that signed up while it was off stays without.
//
// A budget the console sets is a whole number of yuan that covers at least one
// gift. One below the gift would give nothing while the campaign reads as
// running.
func (s *Store) SetSignupGift(ctx context.Context, change SignupGiftChange) (SignupGift, error) {
	var out SignupGift
	budget, ok := budgetUnits(change.DailyBudget)
	expected, known := budgetUnits(change.ExpectedBudget)
	if change.Enabled == nil || change.ExpectedEnabled == nil || !ok || !known ||
		(budget.Valid && (budget.Int64%UnitsPerYuan != 0 || budget.Int64 < SignupGiftUnits || budget.Int64 > MaxSignupDailyBudget)) {
		return out, fault(422, "invalid_signup_gift")
	}
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO ob_trial_campaigns(id,enabled,daily_budget_units,starts_at,ends_at,grant_units,signup)
          VALUES($1,false,NULL,now(),'infinity',$2,true) ON CONFLICT DO NOTHING`, signupCampaign, SignupGiftUnits)
		if err != nil {
			return err
		}
		var enabled bool
		var current sql.NullInt64
		err = tx.QueryRowContext(ctx, "SELECT enabled,daily_budget_units FROM ob_trial_campaigns WHERE signup FOR UPDATE").Scan(&enabled, &current)
		if err != nil {
			return err
		}
		if enabled != *change.ExpectedEnabled || current != expected {
			return fault(409, "signup_gift_changed")
		}
		_, err = tx.ExecContext(ctx, `UPDATE ob_trial_campaigns SET starts_at=CASE WHEN $1 AND NOT enabled THEN now() ELSE starts_at END,
          enabled=$1,daily_budget_units=$2 WHERE signup`, *change.Enabled, budget)
		if err != nil {
			return err
		}
		out, err = readSignupGift(ctx, tx)
		return err
	})
	return out, err
}

// GiveSignupGift credits the account with the sign-up campaign's gift when it
// is owed one, and does nothing otherwise. It runs ahead of every signed-in
// console and desktop request, so the first page a new account loads already
// shows the credit. An account passed over because the day's budget ran out is
// credited by a later request once there is budget again.
func (s *Store) GiveSignupGift(ctx context.Context, user int64) error {
	// Nearly every request ends here, on one read without a lock.
	const owed = `c.signup AND c.enabled AND now()>=c.starts_at AND now()<c.ends_at AND u.created_at>=c.starts_at
          AND u.deleted_at IS NULL AND u.status='active' AND u.balance=0 AND u.frozen_balance=0
          AND NOT EXISTS(SELECT 1 FROM ob_trial_grants g WHERE g.user_id=u.id AND g.campaign_id=c.id)`
	var due bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM ob_trial_campaigns c JOIN users u ON u.id=$1 WHERE `+owed+`
          AND (c.daily_budget_units IS NULL OR COALESCE((SELECT sum(g.grant_units) FROM ob_trial_grants g WHERE g.campaign_id=c.id
            AND g.granted_at>=date_trunc('day',now(),'Asia/Singapore')),0)+c.grant_units<=c.daily_budget_units))`, user).Scan(&due)
	if err != nil || !due {
		return err
	}
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		if err := lockUser(ctx, tx, user); err != nil {
			return err
		}
		var campaign string
		var budget sql.NullInt64
		var amount int64
		// Requests of one account arrive together. The lock lets the first
		// through, and the rest find the gift already given.
		err := tx.QueryRowContext(ctx, `SELECT c.id,c.daily_budget_units,c.grant_units FROM ob_trial_campaigns c JOIN users u ON u.id=$1
          WHERE `+owed+` FOR UPDATE OF c`, user).Scan(&campaign, &budget, &amount)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = grantFrom(ctx, tx, user, campaign, uuid.NewString(), budget, amount)
		return err
	})
	// The gift is not something the account asked for, so a reason it cannot
	// have one is not an error of the request that happened to check.
	var refused *Fault
	if errors.As(err, &refused) {
		return nil
	}
	return err
}
