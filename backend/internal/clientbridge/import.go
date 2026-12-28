package clientbridge

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
)

// Source buckets and their unit must come from a reviewed snapshot.
type ImportRow struct {
	User     int64  `json:"user_id"`
	Currency string `json:"source_currency"`
	Paid     string `json:"paid"`
	Grant    string `json:"grant"`
	Rate     string `json:"exchange_rate"`
	Evidence string `json:"evidence_ref"`
}
type ImportResult struct {
	User  int64  `json:"user_id"`
	State string `json:"state"`
	Paid  string `json:"paid_units,omitempty"`
	Grant string `json:"grant_units,omitempty"`
}

var decimalAmount = regexp.MustCompile(`^(0|[1-9][0-9]{0,19})(\.[0-9]{1,12})?$`)

func unitsText(n int64) string { return strconv.FormatInt(n, 10) }

// wholeUnits reads an amount of wallet units as the database prints it: a
// whole number that is not negative.
func wholeUnits(text string) (int64, error) {
	n, e := strconv.ParseInt(text, 10, 64)
	if e != nil || n < 0 || strconv.FormatInt(n, 10) != text {
		return 0, errors.New("invalid amount")
	}
	return n, nil
}

// ApplyImport has no HTTP entry point. Run it with legacy writers quiesced.
// Accounts with active legacy allowances stay on the original system.
func ApplyImport(ctx context.Context, db *sql.DB, version string, in ImportRow, apply bool) (out ImportResult, err error) {
	out = ImportResult{User: in.User, State: "unverified_source"}
	if version == "" || in.User <= 0 || in.Evidence == "" || (in.Currency != "CNY" && in.Currency != "USD") || !decimalAmount.MatchString(in.Paid) || !decimalAmount.MatchString(in.Grant) || !decimalAmount.MatchString(in.Rate) {
		return out, nil
	}
	tx, e := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: !apply})
	if e != nil {
		return out, e
	}
	defer func() { _ = tx.Rollback() }()
	encoded, e := json.Marshal(in)
	if e != nil {
		return out, e
	}
	finger := digest(string(encoded))
	var srcHash []byte
	var oldVersion string
	e = tx.QueryRowContext(ctx, "SELECT snapshot_hash,migration_version FROM ob_wallet_imports WHERE user_id=$1", in.User).Scan(&srcHash, &oldVersion)
	if e == nil {
		if oldVersion == version && bytes.Equal(srcHash, finger) {
			out.State = "already_applied"
		} else {
			out.State = "snapshot_conflict"
		}
		return out, nil
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return out, e
	}
	sqlText := `SELECT balance=$2::numeric+$3::numeric AND balance>=0 AND frozen_balance=0 AND $4::numeric>0
        AND ($5<>'CNY' OR $4::numeric=1), round(($2::numeric+$3::numeric)*$4::numeric*100000000),
        round($2::numeric*$4::numeric*100000000) FROM users WHERE id=$1 AND deleted_at IS NULL`
	if apply {
		sqlText += " FOR UPDATE"
	}
	var matched bool
	var totalText, paidText string
	e = tx.QueryRowContext(ctx, sqlText, in.User, in.Paid, in.Grant, in.Rate, in.Currency).Scan(&matched, &totalText, &paidText)
	if errors.Is(e, sql.ErrNoRows) {
		out.State = "unknown_user"
		return out, nil
	}
	if e != nil {
		return out, e
	}
	if !matched {
		out.State = "balance_or_unit_mismatch"
		return out, nil
	}
	total, e := wholeUnits(totalText)
	if e != nil {
		out.State = "amount_out_of_range"
		return out, nil
	}
	paid, e := wholeUnits(paidText)
	if e != nil || paid > total {
		out.State = "amount_out_of_range"
		return out, nil
	}
	var blocking bool
	e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM api_keys WHERE user_id=$1 AND deleted_at IS NULL AND status='active')
        OR EXISTS(SELECT 1 FROM user_subscriptions WHERE user_id=$1 AND deleted_at IS NULL AND status='active')
        OR EXISTS(SELECT 1 FROM payment_orders WHERE user_id=$1 AND status NOT IN ('COMPLETED','REFUNDED','CANCELLED','EXPIRED','FAILED'))
        OR EXISTS(SELECT 1 FROM ob_wallets WHERE user_id=$1)`, in.User).Scan(&blocking)
	if e != nil {
		return out, e
	}
	if blocking {
		out.State = "requires_legacy_reconciliation"
		return out, nil
	}
	out.State = "ready"
	out.Paid = paidText
	out.Grant = unitsText(total - paid)
	if !apply {
		return out, nil
	}
	if _, e = tx.ExecContext(ctx, "UPDATE users SET balance=0 WHERE id=$1", in.User); e != nil {
		return out, e
	}
	entry, e := credit(ctx, tx, in.User, "opening", "opening/"+version, paid, total-paid)
	if e != nil {
		return out, e
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO ob_wallet_imports(user_id,migration_version,snapshot_hash,source_currency,source_paid,source_grant,exchange_rate,opening_entry_id,evidence_ref)
        VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, in.User, version, finger, in.Currency, in.Paid, in.Grant, in.Rate, entry, in.Evidence)
	if e != nil {
		return out, e
	}
	out.State = "applied"
	return out, tx.Commit()
}
