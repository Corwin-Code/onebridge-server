package clientbridge

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"strings"
)

// The operator normalizes one supplier statement line. Token counters must
// be present even when measured zero. Responses input includes cached tokens.
type PilotStatement struct {
	Attempt         string `json:"attempt_id"`
	Request         string `json:"client_request_id"`
	Account         int64  `json:"supplier_account_id"`
	SupplierRequest string `json:"supplier_request_id,omitempty"`
	Response        string `json:"response_id"`
	Statement       string `json:"statement_id"`
	Model           string `json:"model"`
	Tool            string `json:"tool"`
	Version         string `json:"tariff_version"`
	Currency        string `json:"currency"`
	Amount          string `json:"amount"`
	Input           *int64 `json:"input_tokens"`
	Read            *int64 `json:"cache_read_tokens"`
	Write           *int64 `json:"cache_write_tokens"`
	Output          *int64 `json:"output_tokens"`
}

type PilotMatch struct {
	Retail   int64 `json:"retail_units"`
	Cost     int64 `json:"cost_units"`
	Recorded bool  `json:"recorded"`
}

func (r PilotStatement) valid() bool {
	return validUUID(r.Attempt) && validUUID(r.Request) && r.Account > 0 && r.Version != "" && routeModel.MatchString(r.Model) &&
		(r.Tool == "codex_cli" || r.Tool == "workbuddy") && opaqueReference.MatchString(r.Response) && opaqueReference.MatchString(r.Statement) &&
		(r.SupplierRequest == "" || opaqueReference.MatchString(r.SupplierRequest)) && quoteDecimal.MatchString(r.Amount) &&
		r.Input != nil && r.Read != nil && r.Write != nil && r.Output != nil && *r.Input >= *r.Read && *r.Read >= 0 && *r.Write == 0 && *r.Output >= 0
}

const matchPilotSQL = `SELECT t.retail_bands,r.captured_units,round($1::numeric*t.exchange_rate*100000000)::bigint,
 m.attempt_id IS NOT NULL
 FROM ob_pilot_attempts a JOIN ob_reservations r ON r.id=a.reservation_id AND r.attempt_id=a.attempt_id
 JOIN ob_pilot_transport h ON h.attempt_id=a.attempt_id
 JOIN ob_pilot_lanes l ON l.base_version=a.base_version
 JOIN ob_pilot_routes p ON p.base_version=l.base_version AND p.tariff_version=r.tariff_version
 JOIN ob_tariff_versions t ON t.version=p.tariff_version
 LEFT JOIN ob_pilot_matches m ON m.attempt_id=a.attempt_id
 WHERE a.attempt_id=$2 AND a.request_id=$3 AND r.request_id=a.request_id
 AND a.account_id=$4 AND a.account_id=p.account_id AND r.receipt_ref=$5 AND t.model=$6
 AND t.tool=$7 AND t.protocol='responses' AND t.version=$8 AND t.purchase_unit=$9
 AND h.http_status=200 AND coalesce(h.request_ref,'')=$10
 AND r.state='settled' AND r.evidence_anomaly IS NULL AND r.reported_units=r.captured_units
 AND r.input_tokens=$11 AND r.cache_read_tokens=$12 AND r.output_tokens=$13
 AND a.input_bound>=r.input_tokens AND r.output_cap=a.output_cap AND a.output_cap>=r.output_tokens
 AND r.fingerprint=a.fingerprint AND r.held_paid+r.held_grant=a.held_units
 AND r.captured_units<=a.held_units AND coalesce(r.cache_creation_tokens,0)=0
 AND ob_pilot_cost(t.source_quote,r.input_tokens,r.cache_read_tokens,r.output_tokens,l.receipt_scale,false)=$1::numeric
 AND ceil($1::numeric*t.exchange_rate*100000000)<=a.slot_units
 AND (m.attempt_id IS NULL OR m.statement_digest=$14)
 AND NOT EXISTS (SELECT FROM ob_pilot_matches other WHERE other.account_id=$4 AND
     (other.statement_id=$15 OR other.response_id=$5) AND other.attempt_id<>a.attempt_id)
 AND (SELECT count(*)=2 AND count(*) FILTER(WHERE kind='reserve')=1 AND count(*) FILTER(WHERE kind='settle')=1
    AND sum(available_paid_delta::numeric+available_grant_delta)=-r.captured_units
    AND sum(held_paid_delta::numeric+held_grant_delta)=0
    AND sum(held_paid_delta+held_grant_delta) FILTER(WHERE kind='reserve')=a.held_units
    FROM ob_wallet_entries w WHERE w.reservation_id=r.id AND w.user_id=r.user_id)`

// Reconciliation never changes the wallet. Pending or late usage goes through
// the existing evidence review path. Conflicting duplicate rows fail closed.
func ReconcilePilot(ctx context.Context, db *sql.DB, r PilotStatement, record bool) (PilotMatch, error) {
	var out PilotMatch
	if !r.valid() {
		return out, errPrivate
	}
	if strings.Contains(r.Amount, ".") {
		r.Amount = strings.TrimSuffix(strings.TrimRight(r.Amount, "0"), ".")
	}
	payload, err := json.Marshal(r)
	if err != nil {
		return out, err
	}
	digest := sha256.Sum256(payload)
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: !record})
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback() }()
	if record {
		if _, err = tx.ExecContext(ctx, `SELECT attempt_id FROM ob_pilot_attempts WHERE attempt_id=$1 FOR UPDATE`, r.Attempt); err != nil {
			return out, err
		}
	}
	var bands []byte
	err = tx.QueryRowContext(ctx, matchPilotSQL, r.Amount, r.Attempt, r.Request, r.Account, r.Response, r.Model, r.Tool, r.Version, r.Currency, r.SupplierRequest, *r.Input, *r.Read, *r.Output, digest[:], r.Statement).Scan(&bands, &out.Retail, &out.Cost, &out.Recorded)
	if err != nil {
		return PilotMatch{}, err
	}
	tariff, err := ParseTariff(bands)
	if err != nil {
		return PilotMatch{}, err
	}
	expected, _, err := tariff.Actual(Tokens{Uncached: *r.Input - *r.Read, Read: *r.Read, Output: *r.Output})
	if err != nil || expected != out.Retail {
		return PilotMatch{}, errPrivate
	}
	if !record || out.Recorded {
		return out, nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ob_pilot_matches(attempt_id,account_id,statement_id,response_id,statement_digest,native_amount,cost_units,retail_units)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, r.Attempt, r.Account, r.Statement, r.Response, digest[:], r.Amount, out.Cost, out.Retail)
	if err != nil {
		return PilotMatch{}, err
	}
	if err = tx.Commit(); err != nil {
		return PilotMatch{}, err
	}
	out.Recorded = true
	return out, nil
}

// PilotAudit returns only allowlisted fields, never request payloads, supplier
// headers, quotes, credentials or user identity. A missing match is visible
// even when a lost response has already aged out of the wallet.
func PilotAudit(ctx context.Context, db *sql.DB, base string) (json.RawMessage, error) {
	var rows []byte
	err := db.QueryRowContext(ctx, `SELECT COALESCE(jsonb_agg(jsonb_build_object(
  'client_request_id',a.request_id,'attempt_id',a.attempt_id,'supplier_account_id',a.account_id,
  'dispatched_at',a.dispatched_at,'payload_sha256',encode(a.fingerprint,'hex'),
  'tariff_version',r.tariff_version,'tool',t.tool,'model',t.model,'final_protocol',t.protocol,
  'entry_protocol',CASE t.tool WHEN 'workbuddy' THEN 'chat' ELSE 'responses' END,
  'max_output_tokens',a.output_cap,'input_bound',a.input_bound,'http_status',h.http_status,
  'wallet_state',r.state,'held_units',a.held_units::text,'captured_units',r.captured_units::text,
  'input_tokens',r.input_tokens,'cache_read_tokens',r.cache_read_tokens,'output_tokens',r.output_tokens,
  'matched',m.attempt_id IS NOT NULL,'cost_units',m.cost_units::text,
  'slot_units',a.slot_units::text,'reported_units',r.reported_units::text,
  'authorized_output_tokens',CASE WHEN r.state='settled' AND r.output_tokens IS NOT NULL THEN least(a.output_cap,r.output_tokens) END,
  'excess_output_tokens',CASE WHEN r.output_tokens IS NOT NULL THEN greatest(0,r.output_tokens-a.output_cap) END,
  'waived_retail_units',CASE WHEN r.state='settled' THEN (r.reported_units-r.captured_units)::text END,
  'estimated_excess_cost_units',CASE WHEN r.state='settled' AND r.output_tokens>a.output_cap THEN
    (round(ob_pilot_cost(t.source_quote,r.input_tokens,r.cache_read_tokens,r.output_tokens,l.receipt_scale,false)*t.exchange_rate*100000000)-
     round(ob_pilot_cost(t.source_quote,r.input_tokens,r.cache_read_tokens,a.output_cap,l.receipt_scale,false)*t.exchange_rate*100000000))::text END,
  'anomaly',r.evidence_anomaly) ORDER BY a.dispatched_at,a.attempt_id),'[]')
 FROM ob_pilot_attempts a JOIN ob_reservations r ON r.id=a.reservation_id
 JOIN ob_tariff_versions t ON t.version=r.tariff_version
 JOIN ob_pilot_lanes l ON l.base_version=a.base_version
 LEFT JOIN ob_pilot_transport h ON h.attempt_id=a.attempt_id
 LEFT JOIN ob_pilot_matches m ON m.attempt_id=a.attempt_id
 WHERE a.base_version=$1`, base).Scan(&rows)
	return rows, err
}
