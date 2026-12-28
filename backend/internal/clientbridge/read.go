package clientbridge

import (
	"context"
	"database/sql"
	"time"
)

// Route is a model as the catalog lists it for one tool. Every route is
// charged by the native gateway at the prices of the model catalog, so none
// carries prices of its own.
//
// Version names the publication the model was listed with. Nothing is charged
// by it: the contract asks for the field, and clients that read it get a
// value that changes when the listing does. Trial says the trial grant can be
// spent on the route, which holds for every route.
type Route struct {
	Tool     string `json:"tool"`
	Protocol string `json:"protocol"`
	Model    string `json:"model"`
	Version  string `json:"tariff_version"`
	Trial    bool   `json:"trial_available"`
	Test     bool   `json:"active_test_allowed"`
}

// Routes lists the models user can ask for, one route for each tool a model is
// offered to: the published models that have a group in use, which is the
// retail group or an exclusive group the account was granted. User zero is
// nobody in particular and gets the retail groups.
//
// Admission picks the group of a request by the same rules, so a route listed
// here is one a request can take, unless the billing engine has no price for
// the model on that group. The handler asks the engine and leaves those out.
func (s *Store) Routes(ctx context.Context, user int64) ([]Route, error) {
	rows, e := s.db.QueryContext(ctx, `SELECT tool,CASE tool WHEN 'claude_code' THEN 'messages' ELSE 'responses' END,
        c.model_id,'catalog/'||c.pricing_version
        FROM public_pricing_catalog c CROSS JOIN LATERAL unnest(c.tools) AS tool
        WHERE c.status='published' AND EXISTS(SELECT 1 FROM (`+nativeGroups+`) r JOIN groups g ON g.id=r.group_id
          WHERE r.model_id=c.model_id AND `+nativeGroupUsable+`)
        ORDER BY tool,c.model_id`, user)
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	result := []Route{}
	for rows.Next() {
		r := Route{Trial: true}
		if e = rows.Scan(&r.Tool, &r.Protocol, &r.Model, &r.Version); e != nil {
			return nil, e
		}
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
