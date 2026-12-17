package clientbridge

import (
	"context"
	"crypto/sha256"
	"database/sql"

	"github.com/google/uuid"
	"github.com/tidwall/sjson"
)

// Transport targets are internal. The credential is fetched only for the
// selected account, at the same time that its send permission is consumed.
type Target struct {
	Group, Account         int64
	Priority, Concurrency  int
	Model, Version, Origin string
}

// Keep the configured group even with zero eligible accounts. The router must
// not mistake a temporarily exhausted pool for a tripped breaker.
func (s *Store) Targets(ctx context.Context, n NativeRequest) ([]Target, error) {
	rows, e := s.db.QueryContext(ctx, `SELECT m.group_id,coalesce(a.account_id,0),m.priority,coalesce(a.concurrency,0),m.upstream_model,t.version,coalesce(a.origin,'')
 FROM ob_tariff_versions src
 JOIN ob_model_routes m ON m.model_id=src.model AND m.pricing_version::text=src.rules->>'catalog_version' AND m.enabled
 JOIN groups g ON g.id=m.group_id AND g.status='active' AND g.deleted_at IS NULL
 JOIN ob_tariff_versions t ON t.model=m.model_id AND t.tool=src.tool AND t.group_id=m.group_id
      AND t.rules->>'catalog_version'=src.rules->>'catalog_version' AND t.retail_bands=src.retail_bands
 JOIN ob_routes r ON r.tariff_version=t.version AND r.enabled
 LEFT JOIN ob_model_accounts a ON (a.model_id,a.pricing_version,a.group_id)=(m.model_id,m.pricing_version,m.group_id)
 WHERE src.version=$1 AND ((src.protocol='responses' AND g.platform='openai') OR (src.protocol='messages' AND g.platform='anthropic'))
 ORDER BY m.priority,a.account_id`, n.Version)
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	var targets []Target
	for rows.Next() {
		var t Target
		if e = rows.Scan(&t.Group, &t.Account, &t.Priority, &t.Concurrency, &t.Model, &t.Version, &t.Origin); e != nil {
			return nil, e
		}
		targets = append(targets, t)
	}
	return targets, rows.Err()
}

type Attempt struct {
	Request string
	Body    []byte
	Key     string
}

// Only a retryable predecessor allows a second attempt, never a replay of
// a completed, in-flight or ambiguous request. Keep the original lock price.
func (s *Store) BeginAttempt(ctx context.Context, n NativeRequest, t Target, ordinal int) (out Attempt, err error) {
	out.Body, err = sjson.SetBytes(n.Body, "model", t.Model)
	if err != nil {
		return out, err
	}
	out.Request = n.RequestID
	if ordinal > 1 {
		out.Request = uuid.NewString()
	}
	sum, original := sha256.Sum256(out.Body), sha256.Sum256(n.Body)
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT a.credentials->>'api_key'
   FROM ob_reservations r JOIN ob_device_bindings b ON (b.user_id,b.id)=(r.user_id,r.binding_id)
   JOIN users u ON u.id=b.user_id JOIN ob_tariff_versions s ON s.version=r.tariff_version
   JOIN public_pricing_catalog p ON p.model_id=s.model AND p.status='published'
   JOIN ob_model_accounts m ON m.model_id=s.model AND m.pricing_version::text=s.rules->>'catalog_version'
   JOIN accounts a ON a.id=m.account_id JOIN groups g ON g.id=m.group_id
   JOIN ob_tariff_versions v ON v.group_id=m.group_id AND v.model=s.model AND v.tool=s.tool AND v.retail_bands=s.retail_bands
      AND v.rules->>'catalog_version'=s.rules->>'catalog_version'
   JOIN ob_routes lane ON lane.tariff_version=v.version AND lane.enabled
   WHERE r.id=$1 AND r.state='dispatching' AND r.deadline>now() AND r.tariff_version=$2 AND r.fingerprint=$3
     AND m.group_id=$4 AND m.account_id=$5 AND m.origin=$6 AND m.upstream_model=$7 AND v.version=$8
     AND ((v.protocol='responses' AND m.platform='openai') OR (v.protocol='messages' AND m.platform='anthropic'))
     AND u.status='active' AND u.deleted_at IS NULL AND b.state='active' AND (b.expires_at IS NULL OR b.expires_at>now())
     AND ($9::integer=1 OR EXISTS(SELECT FROM ob_route_attempts prior WHERE prior.reservation_id=r.id
        AND prior.ordinal=$9::integer-1 AND prior.outcome='retryable'))
   FOR UPDATE OF r FOR SHARE OF b,u,g,a,lane,p`, n.ID, n.Version, original[:], t.Group, t.Account, t.Origin, t.Model, t.Version, ordinal).Scan(&out.Key); err != nil {
			return queryError(err)
		}
		_, e := tx.ExecContext(ctx, `INSERT INTO ob_route_attempts(reservation_id,ordinal,request_id,tariff_version,account_id,body_hash)
    VALUES ($1,$2,$3,$4,$5,$6)`, n.ID, ordinal, out.Request, t.Version, t.Account, sum[:])
		return e
	})
	return
}
func (s *Store) EndAttempt(ctx context.Context, id string, status int, outcome string) error {
	if outcome != "retryable" && outcome != "failed" && outcome != "uncertain" {
		return fault(409, "attempt_conflict")
	}
	res, e := s.db.ExecContext(ctx, `UPDATE ob_route_attempts SET outcome=$2,http_status=NULLIF($3,0)
   WHERE request_id=$1 AND outcome='sending'`, id, outcome, status)
	if e != nil {
		return e
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fault(409, "attempt_conflict")
	}
	return nil
}
