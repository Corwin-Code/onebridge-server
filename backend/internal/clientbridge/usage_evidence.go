package clientbridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

// ReviewedUsage is a private operator input from the supplier's verified
// statement. Only a row echoing the gateway request ID can settle a lost stream.
type ReviewedUsage struct {
	Request string          `json:"client_request_id"`
	Account int64           `json:"supplier_account_id"`
	Version string          `json:"tariff_version"`
	Native  json.RawMessage `json:"native_terminal"`
}

func ReviewUsage(ctx context.Context, db *sql.DB, row ReviewedUsage, apply bool) (*Receipt, error) {
	if _, err := uuid.Parse(row.Request); err != nil || row.Account <= 0 || row.Version == "" || len(row.Native) == 0 {
		return nil, errors.New("missing supplier correlation or terminal evidence")
	}
	var n NativeRequest
	var bands, rules []byte
	var actualAccount sql.NullInt64
	err := db.QueryRowContext(ctx, `SELECT r.id,t.protocol,coalesce(m.upstream_model,t.model),t.retail_bands,t.rules,a.account_id
	   FROM ob_reservations r JOIN ob_tariff_versions t ON t.version=r.tariff_version
	   LEFT JOIN ob_route_attempts a ON a.reservation_id=r.id AND a.outcome IN ('sending','uncertain','completed')
       LEFT JOIN ob_tariff_versions atv ON atv.version=a.tariff_version LEFT JOIN ob_model_routes m ON m.model_id=t.model
          AND m.group_id=atv.group_id AND m.pricing_version::text=t.rules->>'catalog_version'
       WHERE coalesce(a.request_id::text,r.request_id)=$1 AND t.version=$2 AND r.attempt_id IS NOT NULL`, row.Request, row.Version).Scan(&n.ID, &n.Protocol, &n.Model, &bands, &rules, &actualAccount)
	if err != nil {
		return nil, queryError(err)
	}
	if err = json.Unmarshal(rules, &n.Rules); err != nil || (actualAccount.Valid && actualAccount.Int64 != row.Account) || (!actualAccount.Valid && n.Rules.AccountID != row.Account) {
		return nil, errors.New("supplier account mismatch")
	}
	n.Tariff, err = ParseTariff(bands)
	if err != nil {
		return nil, err
	}
	meter := NewMeter(n, time.Now())
	if err = meter.JSON(row.Native); err != nil {
		return nil, err
	}
	receipt, err := meter.Receipt()
	if err != nil {
		return nil, err
	}
	if apply {
		store := Store{db: db}
		err = store.Settle(ctx, n.ID, receipt)
	}
	return receipt, err
}
