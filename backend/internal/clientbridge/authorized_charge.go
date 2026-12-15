package clientbridge

import (
	"context"
	"database/sql"
)

// A hold prices a worst case. Unused input allowance never buys extra output.
// Preserve full observed usage for reconciliation. Reprice once at the locked
// tariff instead of subtracting separately rounded excess tokens.
func (r *Receipt) authorized(t Tariff, cap int64) (amount, savings int64, ok bool) {
	m := r.Metering
	if m.Input == nil || m.Output == nil || m.CacheRead == nil || *m.Input < 0 ||
		*m.Output < 0 || *m.CacheRead < 0 || *m.CacheRead > *m.Input || cap < 1 {
		return 0, 0, false
	}
	n := Tokens{Uncached: *m.Input - *m.CacheRead, Read: *m.CacheRead, Output: *m.Output, Writes: r.writes}
	var created int64
	if m.CacheCreation != nil {
		created = *m.CacheCreation
	}
	if created < 0 || created > n.Uncached {
		return 0, 0, false
	}
	n.Uncached -= created
	for _, v := range n.Writes {
		if v < 0 || v > created {
			return 0, 0, false
		}
		created -= v
	}
	if created != 0 {
		return 0, 0, false
	}
	raw, _, err := t.Actual(n)
	if err != nil || raw != r.RetailUnits {
		return 0, 0, false
	}
	n.Output = min(n.Output, cap)
	amount, savings, err = t.Actual(n)
	return amount, savings, err == nil && amount <= raw
}

// Stop both private tools sharing the same account in the wallet transaction.
// Already reserved sends must still pass Dispatch's route and statement checks.
func stopBoundViolation(ctx context.Context, tx *sql.Tx, version string) error {
	_, err := tx.ExecContext(ctx, `UPDATE ob_routes SET enabled=false
        WHERE tariff_version=coalesce((SELECT base_version FROM ob_catalog_tariffs WHERE tariff_version=$1),$1)
        OR tariff_version IN (SELECT base_version FROM ob_pilot_routes WHERE account_id=(
            SELECT account_id FROM ob_pilot_routes WHERE tariff_version=$1))`, version)
	return err
}

func (r *Receipt) violation(held, cap int64, bound sql.NullInt64) bool {
	m := r.Metering
	return r.RetailUnits > held || (m.Output != nil && *m.Output > cap) ||
		(bound.Valid && (m.Input == nil || m.Output == nil || m.CacheRead == nil || *m.Input > bound.Int64))
}

// Never turn an ambiguous input band or unprovable overrun into a charge.
// Keep the hold pending until reviewed or released at its original deadline.
func (r *Receipt) limit(ctx context.Context, tx *sql.Tx, version string, cap int64, bound sql.NullInt64) (int64, *int64, bool, error) {
	m := r.Metering
	if bound.Valid && (m.Input == nil || *m.Input > bound.Int64 || m.Output == nil || m.CacheRead == nil) {
		return 0, nil, false, nil
	}
	if !bound.Valid && (m.Output == nil || *m.Output <= cap) {
		return r.RetailUnits, m.Savings, true, nil
	}
	var raw []byte
	if err := tx.QueryRowContext(ctx, "SELECT retail_bands FROM ob_tariff_versions WHERE version=$1", version).Scan(&raw); err != nil {
		return 0, nil, false, err
	}
	t, err := ParseTariff(raw)
	if err != nil {
		return 0, nil, false, nil
	}
	amount, saved, ok := r.authorized(t, cap)
	return amount, &saved, ok, nil
}
