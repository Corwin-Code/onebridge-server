package clientbridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

// Route is a model as the catalog lists it for one tool. Version and Bands are
// those of the prepaid tariff it was published with. They are what a request
// of WorkBuddy is held and settled at. Claude Code and Codex are charged by the
// native gateway at the prices of the model catalog, so their routes carry no
// Bands.
type Route struct {
	Tool     string          `json:"tool"`
	Protocol string          `json:"protocol"`
	Model    string          `json:"model"`
	Version  string          `json:"tariff_version"`
	Trial    bool            `json:"trial_available"`
	Test     bool            `json:"active_test_allowed"`
	Bands    json.RawMessage `json:"retail_token_bands,omitempty"`
}

func (s *Store) Routes(ctx context.Context, user int64) ([]Route, error) {
	rows, e := s.db.QueryContext(ctx, `SELECT DISTINCT ON (t.tool,t.model) t.tool,t.protocol,t.model,t.version,r.trial_available,r.active_test_allowed,t.retail_bands
        FROM ob_effective_routes r JOIN ob_tariff_versions t ON t.version=r.tariff_version JOIN groups g ON g.id=t.group_id
        WHERE r.enabled AND NOT (t.rules ? 'pilot_binding') AND EXISTS(SELECT 1 FROM public_pricing_catalog c WHERE c.model_id=t.model AND c.status='published') AND t.purchase_unit IN ('USD','CNY') AND t.effective_at<=now() AND g.status='active' AND g.deleted_at IS NULL AND g.subscription_type='standard'
        AND (NOT g.is_exclusive OR EXISTS(SELECT 1 FROM user_allowed_groups a WHERE a.group_id=g.id AND a.user_id=$1))
        ORDER BY t.tool,t.model,t.effective_at DESC,t.version`, user)
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	result := []Route{}
	for rows.Next() {
		var r Route
		var raw []byte
		if e = rows.Scan(&r.Tool, &r.Protocol, &r.Model, &r.Version, &r.Trial, &r.Test, &raw); e != nil {
			return nil, e
		}
		r.Bands = raw
		result = append(result, r)
	}
	return result, rows.Err()
}

type Usage struct {
	Request       string    `json:"request_id"`
	Tool          string    `json:"tool,omitempty"`
	Model         string    `json:"model"`
	State         string    `json:"state"`
	Version       string    `json:"tariff_version,omitempty"`
	Charged       *string   `json:"charged_units,omitempty"`
	Occurred      time.Time `json:"occurred_at"`
	Input         *int64    `json:"input_tokens,omitempty"`
	Output        *int64    `json:"output_tokens,omitempty"`
	CacheRead     *int64    `json:"cache_read_tokens,omitempty"`
	CacheCreation *int64    `json:"cache_creation_tokens,omitempty"`
	TTFT          *int64    `json:"ttft_ms,omitempty"`
}
type Summary struct {
	Available string    `json:"available_units"`
	Arrears   string    `json:"arrears_units"`
	Held      string    `json:"held_units"`
	Currency  string    `json:"credit_currency"`
	Scale     int       `json:"credit_scale"`
	AsOf      time.Time `json:"as_of"`
	Spent     string    `json:"today_spent_units"`
	Savings   *string   `json:"cache_savings_units,omitempty"`
	Recent    []Usage   `json:"recent_usage"`
}

func (s *Store) Summary(ctx context.Context, user int64) (out Summary, err error) {
	out.Currency = "CNY"
	out.Scale = 8
	out.Recent = []Usage{}
	tx, e := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if e != nil {
		return out, e
	}
	defer func() { _ = tx.Rollback() }()
	// Native usage can leave the balance in debt. The contract has no negative
	// amount, so an account in debt reads as having nothing to spend and the
	// debt is reported on its own. Native usage is charged when the request
	// ends: it counts as spent on the day of the charge and has no tariff
	// version.
	e = tx.QueryRowContext(ctx, `WITH spent AS (
          SELECT captured_units AS units,cache_difference_units AS saved FROM ob_reservations WHERE user_id=$1 AND state='settled'
            AND settled_at >= date_trunc('day',now(),'Asia/Singapore') AND settled_at<=now()
          UNION ALL SELECT charged_units,cache_difference_units FROM ob_native_usage WHERE user_id=$1
            AND occurred_at >= date_trunc('day',now(),'Asia/Singapore') AND occurred_at<=now())
        SELECT now(),COALESCE((SELECT GREATEST(available_paid+available_grant,0)::text FROM ob_wallets WHERE user_id=$1),'0'),
        COALESCE((SELECT GREATEST(-(available_paid+available_grant),0)::text FROM ob_wallets WHERE user_id=$1),'0'),
        COALESCE((SELECT (held_paid+held_grant)::text FROM ob_wallets WHERE user_id=$1),'0'),
        COALESCE(SUM(units),0)::text,
        CASE WHEN count(*)=count(saved) THEN GREATEST(0,COALESCE(SUM(saved),0))::text END
        FROM spent`, user).Scan(&out.AsOf, &out.Available, &out.Arrears, &out.Held, &out.Spent, &out.Savings)
	if e != nil {
		return out, e
	}
	// A charge whose usage record has not been written yet is still listed, with
	// the model unknown.
	rows, e := tx.QueryContext(ctx, `SELECT * FROM (
        (SELECT r.request_id,t.tool,t.model,CASE WHEN r.state IN ('settled','released') THEN r.state ELSE 'pending' END,
          r.tariff_version,r.captured_units::text,COALESCE(r.settled_at,r.created_at) AS at,r.input_tokens,r.output_tokens,r.cache_read_tokens,r.cache_creation_tokens,r.ttft_ms
          FROM ob_reservations r JOIN ob_tariff_versions t ON r.tariff_version=t.version WHERE r.user_id=$1
          ORDER BY COALESCE(r.settled_at,r.created_at) DESC,r.id LIMIT 25)
        UNION ALL
        (SELECT request_id,COALESCE(tool,''),COALESCE(model,'unknown'),'settled','',charged_units::text,occurred_at,input_tokens,output_tokens,cache_read_tokens,cache_creation_tokens,ttft_ms
          FROM ob_native_usage WHERE user_id=$1 ORDER BY entry_id DESC LIMIT 25)) recent
        ORDER BY at DESC,request_id LIMIT 25`, user)
	if e != nil {
		return out, e
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var u Usage
		e = rows.Scan(&u.Request, &u.Tool, &u.Model, &u.State, &u.Version, &u.Charged, &u.Occurred, &u.Input, &u.Output, &u.CacheRead, &u.CacheCreation, &u.TTFT)
		if e != nil {
			return out, e
		}
		out.Recent = append(out.Recent, u)
	}
	if e = rows.Err(); e != nil {
		return out, e
	}
	return out, tx.Commit()
}
