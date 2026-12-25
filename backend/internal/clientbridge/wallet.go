package clientbridge

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
)

// One wallet may keep this many commercial sends in flight. Each hold bounds
// its own request; this bounds how far concurrent sends can outrun the wallet
// when a settlement exceeds its hold.
const openSendLimit = 10

// These values are produced by the server's tariff calculator at admission.
type Admission struct {
	UserID                              int64
	BindingID, RequestID, TariffVersion string
	BodyHash                            []byte
	OutputCap, Hold, InputBound         int64
	EvidenceDeadline                    time.Time
}

func (s *Store) Reserve(ctx context.Context, a Admission) (id string, err error) {
	if a.UserID <= 0 || a.RequestID == "" || a.TariffVersion == "" || len(a.BodyHash) != 32 || a.Hold <= 0 || a.OutputCap < 1 || !a.EvidenceDeadline.After(time.Now()) {
		return "", fault(422, "unsupported_budget_profile")
	}
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		b, e := lockWallet(ctx, tx, a.UserID)
		if e != nil {
			return e
		}
		var hash []byte
		var version, binding string
		var cap, held, bound int64
		e = tx.QueryRowContext(ctx, `SELECT id,fingerprint,tariff_version,output_cap,held_paid+held_grant,COALESCE(binding_id::text,''),COALESCE(input_bound,0)
            FROM ob_reservations WHERE user_id=$1 AND request_id=$2`, a.UserID, a.RequestID).Scan(&id, &hash, &version, &cap, &held, &binding, &bound)
		if e == nil {
			if !bytes.Equal(hash, a.BodyHash) || cap != a.OutputCap || held != a.Hold || version != a.TariffVersion || binding != a.BindingID || bound != a.InputBound {
				return fault(409, "reservation_conflict")
			}
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		var trialRoute, pilot bool
		e = tx.QueryRowContext(ctx, `SELECT r.trial_available,t.rules ? 'pilot_binding' FROM ob_effective_routes r JOIN ob_tariff_versions t ON t.version=r.tariff_version
            JOIN groups g ON g.id=t.group_id JOIN ob_device_bindings b ON (b.tool=t.tool OR b.tool='universal') WHERE r.enabled AND t.effective_at<=now() AND t.version=$1
            AND (NOT (t.rules ? 'pilot_binding') OR (b.tool=t.tool AND b.id::text=t.rules->>'pilot_binding'))
            AND b.user_id=$2 AND b.id=$3 AND b.state='active' AND (b.expires_at IS NULL OR b.expires_at>now()) AND g.status='active' AND g.deleted_at IS NULL
            AND (NOT g.is_exclusive OR EXISTS (SELECT 1 FROM user_allowed_groups a WHERE a.user_id=$2 AND a.group_id=g.id))`, a.TariffVersion, a.UserID, a.BindingID).Scan(&trialRoute, &pilot)
		if errors.Is(e, sql.ErrNoRows) {
			return fault(503, "route_budget_unverified")
		}
		if e != nil {
			return e
		}
		if pilot && (b.grant+b.heldGrant > 0 || b.paid+b.grant+b.heldPaid+b.heldGrant <= 5*UnitsPerYuan) {
			if a.OutputCap > 4096 {
				return fault(422, "unsupported_budget_profile")
			}
			var busy bool
			e = tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM ob_reservations WHERE user_id=$1 AND state IN ('reserved','dispatching','pending_evidence'))", a.UserID).Scan(&busy)
			if e != nil {
				return e
			}
			if busy {
				return fault(429, "concurrency_limited")
			}
		}
		if !pilot {
			// A send older than an hour has lost its process and no longer
			// occupies the supplier. The deadline sweep releases its hold.
			var open int64
			e = tx.QueryRowContext(ctx, `SELECT count(*) FROM ob_reservations WHERE user_id=$1 AND state IN ('reserved','dispatching')
                AND created_at>now()-interval '1 hour'`, a.UserID).Scan(&open)
			if e != nil {
				return e
			}
			if open >= openSendLimit {
				return fault(429, "concurrency_limited")
			}
		}
		spendableGrant := b.grant
		if !trialRoute {
			spendableGrant = 0
		}
		if a.Hold > spendableGrant+b.paid {
			return fault(402, "insufficient_budget")
		}
		g := min(spendableGrant, a.Hold)
		p := a.Hold - g
		id = uuid.NewString()
		_, e = tx.ExecContext(ctx, `INSERT INTO ob_reservations(id,user_id,binding_id,request_id,fingerprint,tariff_version,output_cap,held_paid,held_grant,state,deadline,input_bound)
            VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'reserved',$10,NULLIF($11::bigint,0))`, id, a.UserID, a.BindingID, a.RequestID, a.BodyHash, a.TariffVersion, a.OutputCap, p, g, a.EvidenceDeadline, a.InputBound)
		if e != nil {
			return e
		}
		_, e = record(ctx, tx, a.UserID, "reserve/"+id, "reserve", id, delta{-p, -g, p, g})
		return e
	})
	return
}

// Dispatch consumes the single logical dispatch permission, rechecking the binding
// under a row lock shared with revocation. Network I/O starts after commit.
func (s *Store) Dispatch(ctx context.Context, id string, finalHash []byte, finalCap int64) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var model string
		var allow []byte
		var pilot bool
		err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT m.upstream_model FROM ob_model_routes m WHERE m.model_id=t.model
       AND m.pricing_version::text=t.rules->>'catalog_version' AND m.group_id=t.group_id),t.model),g.model_allowlist,t.rules ? 'pilot_binding' FROM ob_reservations r
        JOIN ob_device_bindings b ON (r.user_id,r.binding_id)=(b.user_id,b.id)
        JOIN users u ON u.id=b.user_id JOIN ob_tariff_versions t ON t.version=r.tariff_version
        JOIN groups g ON g.id=t.group_id LEFT JOIN ob_catalog_tariffs ct ON ct.tariff_version=t.version
        JOIN ob_routes a ON a.tariff_version=COALESCE(ct.base_version,t.version)
        WHERE r.id=$1 AND b.state='active' AND (b.expires_at IS NULL OR b.expires_at>now()) AND u.status='active' AND u.deleted_at IS NULL
        AND g.status='active' AND g.deleted_at IS NULL AND g.subscription_type='standard' AND a.enabled
        AND (NOT (t.rules ? 'pilot_binding') OR (b.tool=t.tool AND b.id::text=t.rules->>'pilot_binding'
            AND EXISTS(SELECT FROM ob_effective_routes e WHERE e.enabled AND e.tariff_version=t.version)))
        AND (NOT g.is_exclusive OR EXISTS(SELECT 1 FROM user_allowed_groups ag WHERE ag.user_id=u.id AND ag.group_id=g.id))
        FOR SHARE OF b,u,g,a`, id).Scan(&model, &allow, &pilot)
		if errors.Is(err, sql.ErrNoRows) {
			return fault(403, "device_revoked")
		}
		if err != nil {
			return err
		}
		var policy service.GroupModelAllowlist
		if json.Unmarshal(allow, &policy) != nil || !policy.Allows(model) {
			return fault(403, "model_not_allowed")
		}
		var sent string
		err = tx.QueryRowContext(ctx, `UPDATE ob_reservations r SET state='dispatching',attempt_id=$2
            WHERE r.id=$1 AND r.state='reserved' AND r.deadline>now() AND r.fingerprint=$3 AND r.output_cap=$4
            RETURNING attempt_id`, id, uuid.NewString(), finalHash, finalCap).Scan(&sent)
		if errors.Is(err, sql.ErrNoRows) {
			return fault(409, "dispatch_unavailable")
		}
		if err == nil && pilot {
			return chargePilotSlot(ctx, tx, id)
		}
		return err
	})
}

type Metering struct {
	Input, Output, CacheRead, CacheCreation, TTFT, Savings *int64
}
type Receipt struct {
	Reference   string
	RetailUnits int64
	Metering    Metering
	writes      map[string]int64 // validated cache creation split by TTL
}

func (s *Store) MarkUncertain(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE ob_reservations SET state='pending_evidence' WHERE id=$1 AND state='dispatching'", id)
	return err
}

func logDiscrepancy(ctx context.Context, tx *sql.Tx, id, state string, receipt *Receipt) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO ob_receipt_discrepancies(reservation_id,reference,reported_units,observed_state)
                VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, id, receipt.Reference, receipt.RetailUnits, state)
	return err
}

// Settle captures once. A nil receipt releases an unsent hold or an expired
// unresolved send. A late receipt cannot debit a previously released wallet.
func (s *Store) Settle(ctx context.Context, id string, receipt *Receipt) error {
	var terminalConflict bool
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		var user, p, g, cap int64
		var version, state string
		var oldRef sql.NullString
		var oldCost, inputBound sql.NullInt64
		var expired, pilot, trial bool
		err := tx.QueryRowContext(ctx, "SELECT user_id FROM ob_reservations WHERE id=$1", id).Scan(&user)
		if err != nil {
			return queryError(err)
		}
		available, err := lockWallet(ctx, tx, user)
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT held_paid,held_grant,tariff_version,state,receipt_ref,COALESCE(reported_units,captured_units),deadline<=now(),output_cap,input_bound,
              (SELECT t.rules ? 'pilot_binding' FROM ob_tariff_versions t WHERE t.version=r.tariff_version),
              coalesce((SELECT a.trial_available FROM ob_routes a LEFT JOIN ob_catalog_tariffs ct ON ct.base_version=a.tariff_version
                WHERE ct.tariff_version=r.tariff_version LIMIT 1),false)
            FROM ob_reservations r WHERE id=$1 FOR UPDATE OF r`, id).Scan(&p, &g, &version, &state, &oldRef, &oldCost, &expired, &cap, &inputBound, &pilot, &trial)
		if err != nil {
			return err
		}
		if receipt != nil && (receipt.Reference == "" || receipt.RetailUnits < 0) {
			return fault(422, "invalid_receipt")
		}
		breach := pilot && receipt != nil && state != "reserved" && receipt.violation(p+g, cap, inputBound)
		if state == "settled" && receipt != nil && oldRef.String == receipt.Reference && oldCost.Int64 == receipt.RetailUnits {
			return nil
		}
		if breach {
			if err = stopBoundViolation(ctx, tx, version); err != nil {
				return err
			}
		}
		if state == "settled" || state == "released" {
			if state == "released" && receipt == nil {
				return nil
			}
			if receipt != nil {
				err = logDiscrepancy(ctx, tx, id, state, receipt)
				if err != nil {
					return err
				}
			}
			terminalConflict = true
			return nil
		}
		var amount int64
		var ref, reported, anomaly any
		var m Metering
		kind, next := "release", "released"
		if receipt != nil && expired && state != "reserved" {
			if err = logDiscrepancy(ctx, tx, id, "released", receipt); err != nil {
				return err
			}
			terminalConflict = true
			receipt = nil
		}
		if receipt == nil {
			if state != "reserved" && !expired {
				var rejected bool
				if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM ob_reservations r JOIN ob_tariff_versions t ON t.version=r.tariff_version
                WHERE r.id=$1 AND t.rules ? 'catalog_version' AND NOT EXISTS(
                SELECT FROM ob_route_attempts a WHERE a.reservation_id=r.id AND a.outcome NOT IN ('failed','retryable')))`, id).Scan(&rejected); err != nil {
					return err
				}
				if !rejected {
					return fault(409, "awaiting_evidence")
				}
			}
		} else {
			if state == "reserved" {
				return fault(409, "request_not_sent")
			}
			kind, next = "settle", "settled"
			amount = min(receipt.RetailUnits, p+g)
			ref = receipt.Reference
			m = receipt.Metering
			reported = receipt.RetailUnits
			if breach {
				anomaly = "supplier_bound_exceeded"
				limited, saved, valid, limitErr := receipt.limit(ctx, tx, version, cap, inputBound)
				if limitErr != nil {
					return limitErr
				}
				if err = logDiscrepancy(ctx, tx, id, "supplier_bound_exceeded", receipt); err != nil {
					return err
				}
				if !valid {
					terminalConflict = true
					_, err = tx.ExecContext(ctx, `UPDATE ob_reservations SET state='pending_evidence',
						evidence_anomaly='supplier_bound_exceeded' WHERE id=$1`, id)
					return err
				}
				amount = min(amount, limited)
				m.Savings = saved
			}
		}
		// A commercial receipt is priced from all observed usage, even when
		// output exceeded the requested cap. Never debit another open hold.
		var extraPaid, extraGrant int64
		if !pilot && next == "settled" && receipt.RetailUnits > amount {
			shortage := receipt.RetailUnits - amount
			if trial {
				extraGrant = min(shortage, available.grant)
			}
			// Native usage can leave the paid balance in debt. A debt covers
			// nothing, and taking it here would credit the account instead.
			extraPaid = min(shortage-extraGrant, max(available.paid, 0))
			if extraGrant+extraPaid < shortage {
				anomaly = "insufficient_available_balance"
				if err = logDiscrepancy(ctx, tx, id, "insufficient_available_balance", receipt); err != nil {
					return err
				}
			}
		}
		if next == "settled" && !pilot {
			_, err = tx.ExecContext(ctx, `UPDATE ob_route_attempts SET outcome='completed',http_status=200
             WHERE reservation_id=$1 AND outcome IN ('sending','uncertain')`, id)
			if err != nil {
				return err
			}
		}
		fromGrant := min(amount, g)
		_, err = record(ctx, tx, user, "terminal/"+id, kind, id, delta{p - (amount - fromGrant) - extraPaid, g - fromGrant - extraGrant, -p, -g})
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE ob_reservations SET state=$2,captured_units=$3,receipt_ref=$4,settled_at=now(),
          input_tokens=$5,output_tokens=$6,cache_read_tokens=$7,cache_creation_tokens=$8,ttft_ms=$9,cache_difference_units=$10,reported_units=$11,evidence_anomaly=COALESCE($12,evidence_anomaly), additional_units=$13 WHERE id=$1`,
			id, next, amount+extraPaid+extraGrant, ref, m.Input, m.Output, m.CacheRead, m.CacheCreation, m.TTFT, m.Savings, reported, anomaly, extraPaid+extraGrant)
		return err
	})
	if err == nil && terminalConflict {
		return fault(409, "settlement_conflict")
	}
	return err
}

// How long a hold with nothing outstanding may wait for the handler that owns
// it. Past this the handler is gone: it crashed, or its release failed.
const idleHoldLimit = 15 * time.Minute

// ReleaseExpired releases holds that reached their evidence deadline. A hold
// with nothing outstanding does not wait that long: no request was dispatched
// for it, or the supplier refused every one, so no evidence can arrive. This
// only picks candidates. Settle decides whether each may be released.
func (s *Store) ReleaseExpired(ctx context.Context, limit int) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM ob_reservations r WHERE state IN ('reserved','dispatching','pending_evidence')
        AND (deadline<=now() OR (created_at<=now()-make_interval(secs=>$2) AND (state='reserved' OR (
          EXISTS(SELECT FROM ob_tariff_versions t WHERE t.version=r.tariff_version AND t.rules ? 'catalog_version')
          AND NOT EXISTS(SELECT FROM ob_route_attempts a WHERE a.reservation_id=r.id AND a.outcome NOT IN ('failed','retryable'))))))
        ORDER BY deadline LIMIT $1`, limit, idleHoldLimit.Seconds())
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = errors.Join(rows.Err(), rows.Close())
	if err != nil {
		return err
	}
	// One hold that cannot be released must not keep the others waiting.
	var failed error
	for _, id := range ids {
		err = s.Settle(ctx, id, nil)
		var f *Fault
		if err == nil || (errors.As(err, &f) && (f.Reason == "settlement_conflict" || f.Reason == "awaiting_evidence")) {
			continue
		}
		if ctx.Err() != nil {
			return err
		}
		failed = errors.Join(failed, err)
	}
	_, err = s.db.ExecContext(ctx, "UPDATE ob_bind_operations SET sealed_key=NULL WHERE sealed_key IS NOT NULL AND replay_until<=now()")
	return errors.Join(failed, err)
}
