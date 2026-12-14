package clientbridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"
)

type PilotLane struct {
	Base    string `json:"base_version"`
	Posts   int    `json:"posts"`
	PerPost int64  `json:"per_post_units"`
	Scale   *int   `json:"receipt_scale"`
	Trial   bool   `json:"allow_trial"`
}

// A file covers only the gateway allocation. Direct calls have a separate
// allowance and cannot be authorized with this command.
type PilotBudget struct {
	Campaign  string      `json:"campaign_id"`
	Approval  string      `json:"approval_sha256"`
	Starts    time.Time   `json:"starts_at"`
	Ends      time.Time   `json:"ends_at"`
	Total     int64       `json:"total_units"`
	Account   int64       `json:"account_units"`
	FiveHour  int64       `json:"five_hour_units"`
	SevenDay  int64       `json:"seven_day_units"`
	Posts     int         `json:"posts"`
	HardLimit bool        `json:"provider_limits_verified"`
	Lanes     []PilotLane `json:"lanes"`
}

// ArmPilot is an operator-only, one-shot transaction. A duplicate campaign,
// approval, or base version cannot reset consumption or reopen a stopped lane.
func ArmPilot(ctx context.Context, db *sql.DB, b PilotBudget) error {
	if !validUUID(b.Campaign) || !privateDigest.MatchString(b.Approval) || !b.HardLimit || len(b.Lanes) == 0 || len(b.Lanes) > 32 {
		return errPrivate
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, `SELECT version FROM ob_catalog_revision FOR UPDATE`); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ob_pilot_campaigns(id,approval_sha256,starts_at,ends_at,post_limit,total_units,account_units,five_hour_units,seven_day_units)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, b.Campaign, b.Approval, b.Starts, b.Ends, b.Posts, b.Total, b.Account, b.FiveHour, b.SevenDay)
	if err != nil {
		return err
	}
	for _, l := range b.Lanes {
		if l.Scale == nil || l.PerPost > b.Account || l.PerPost > b.FiveHour || l.Posts > b.Posts {
			return errPrivate
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO ob_pilot_lanes(base_version,campaign_id,post_limit,per_post_units,receipt_scale)
   VALUES($1,$2,$3,$4,$5)`, l.Base, b.Campaign, l.Posts, l.PerPost, *l.Scale)
		if err != nil {
			return err
		}
		var enabled bool
		err = tx.QueryRowContext(ctx, `UPDATE ob_routes SET enabled=true,trial_available=$2
   WHERE tariff_version=$1 AND NOT enabled AND NOT active_test_allowed RETURNING enabled`, l.Base, l.Trial).Scan(&enabled)
		if err != nil {
			return err
		}
		if err = tx.QueryRowContext(ctx, `SELECT enabled FROM ob_effective_routes WHERE base_version=$1`, l.Base).Scan(&enabled); err != nil || !enabled {
			return errPrivate
		}
	}
	return tx.Commit()
}

// Only a live, pinned reservation can use an account isolated from the shared
// scheduler. Never return credentials in API payloads or log them.
func (s *Store) PrivateSendKey(ctx context.Context, id string) (string, error) {
	var key string
	err := s.db.QueryRowContext(ctx, `SELECT a.credentials->>'api_key' FROM ob_reservations r
 JOIN ob_pilot_routes p ON (p.tariff_version,p.user_id,p.binding_id)=(r.tariff_version,r.user_id,r.binding_id)
 JOIN ob_effective_routes e ON e.tariff_version=p.tariff_version AND e.enabled
 JOIN accounts a ON a.id=p.account_id
 WHERE r.id=$1 AND r.state='reserved' AND r.deadline>now()`, id).Scan(&key)
	return key, err
}

// The caller has already locked the binding and base switch. Locking the
// account and campaign serializes cross-tool and cross-instance admissions.
// Read the aggregates in a NEW statement after any lock wait (READ COMMITTED).
func chargePilotSlot(ctx context.Context, tx *sql.Tx, id string) error {
	var campaign string
	var account int64
	err := tx.QueryRowContext(ctx, `SELECT c.id,k.id FROM ob_reservations r
 JOIN ob_pilot_routes v ON (v.tariff_version,v.binding_id,v.user_id)=(r.tariff_version,r.binding_id,r.user_id)
 JOIN ob_pilot_lanes l ON l.base_version=v.base_version JOIN ob_pilot_campaigns c ON c.id=l.campaign_id
 JOIN accounts k ON k.id=v.account_id JOIN ob_tariff_versions t ON t.version=v.tariff_version
 JOIN public_pricing_catalog p ON p.model_id=t.model
 WHERE r.id=$1 FOR UPDATE OF c,k FOR SHARE OF p`, id).Scan(&campaign, &account)
	if err != nil {
		return err
	}
	var bound, cap, hold int64
	var bands, rules []byte
	err = tx.QueryRowContext(ctx, `SELECT r.input_bound,r.output_cap,r.held_paid+r.held_grant,t.retail_bands,t.rules
    FROM ob_reservations r JOIN ob_tariff_versions t ON t.version=r.tariff_version WHERE r.id=$1`, id).Scan(&bound, &cap, &hold, &bands, &rules)
	if err != nil {
		return err
	}
	tariff, err := ParseTariff(bands)
	if err != nil {
		return err
	}
	want, err := tariff.UpperBound(bound, cap)
	var n NativeRules
	if err != nil || json.Unmarshal(rules, &n) != nil || bound <= 0 || bound > n.MaxInput || cap > n.Maximum || want != hold {
		return errPrivate
	}
	err = tx.QueryRowContext(ctx, `WITH spent AS (
  SELECT x.*,l.campaign_id FROM ob_pilot_attempts x JOIN ob_pilot_lanes l USING(base_version)
  WHERE l.campaign_id=$2 OR x.account_id=$3
 ), clock AS MATERIALIZED (SELECT clock_timestamp() at_time)
 INSERT INTO ob_pilot_attempts(attempt_id,reservation_id,request_id,base_version,account_id,
    input_bound,output_cap,fingerprint,held_units,slot_units)
 SELECT r.attempt_id,r.id,r.request_id,l.base_version,p.account_id,
    r.input_bound,r.output_cap,r.fingerprint,r.held_paid+r.held_grant,l.per_post_units
 FROM ob_reservations r JOIN ob_pilot_routes p ON p.tariff_version=r.tariff_version
 JOIN ob_tariff_versions t ON t.version=r.tariff_version
 JOIN ob_effective_routes e ON e.tariff_version=r.tariff_version AND e.enabled
 JOIN ob_pilot_lanes l ON l.base_version=p.base_version
 JOIN ob_pilot_campaigns c ON c.id=l.campaign_id CROSS JOIN clock
 WHERE r.id=$1 AND p.account_id=$3 AND c.id=$2 AND r.state='dispatching'
 AND clock.at_time>=c.starts_at AND clock.at_time<c.ends_at AND r.deadline>clock.at_time
 AND ceil(ob_pilot_cost(t.source_quote,r.input_bound,0,r.output_cap,l.receipt_scale,true)
          *t.exchange_rate*100000000)<=l.per_post_units
 AND (SELECT count(*) FROM spent WHERE base_version=l.base_version)<l.post_limit
 AND (SELECT count(*) FROM spent WHERE campaign_id=c.id)<c.post_limit
 AND (SELECT coalesce(sum(slot_units),0) FROM spent WHERE campaign_id=c.id)+l.per_post_units<=c.total_units
 AND (SELECT coalesce(sum(slot_units),0) FROM spent WHERE campaign_id=c.id AND account_id=$3)+l.per_post_units<=c.account_units
 AND (SELECT coalesce(sum(slot_units),0) FROM spent WHERE account_id=$3 AND dispatched_at>clock.at_time-interval '5 hours')+l.per_post_units<=c.five_hour_units
 AND (SELECT coalesce(sum(slot_units),0) FROM spent WHERE account_id=$3 AND dispatched_at>clock.at_time-interval '7 days')+l.per_post_units<=c.seven_day_units
 AND NOT EXISTS (SELECT FROM spent x LEFT JOIN ob_pilot_matches m USING(attempt_id)
                 WHERE x.account_id=$3 AND m.attempt_id IS NULL)
 RETURNING account_id`, id, campaign, account).Scan(&account)
	if errors.Is(err, sql.ErrNoRows) {
		return fault(429, "private_budget_unavailable")
	}
	return err
}

var opaqueReference = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,191}$`)

// One row per physical POST, including a transport error (status zero).
// No payloads, prompts, bearer headers or raw HTTP error strings.
func (s *Store) RecordPilotTransport(ctx context.Context, id string, status int, requestRef string) error {
	var ref any
	if requestRef != "" && !opaqueReference.MatchString(requestRef) {
		return errPrivate
	}
	if requestRef != "" {
		ref = requestRef
	}
	var attempt string
	return s.db.QueryRowContext(ctx, `INSERT INTO ob_pilot_transport(attempt_id,http_status,request_ref)
 SELECT attempt_id,$2,$3 FROM ob_pilot_attempts WHERE reservation_id=$1 RETURNING attempt_id`, id, status, ref).Scan(&attempt)
}
