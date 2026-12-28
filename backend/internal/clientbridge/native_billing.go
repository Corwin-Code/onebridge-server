package clientbridge

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// NativeAdmission is a device key request that the native gateway serves. It
// is priced from the usage the supplier reports and charged to the wallet after
// the response, so nothing is held for it here.
type NativeAdmission struct {
	Model   string
	GroupID int64
	// KeyID is the api_keys row usage is attributed to. It is not a credential.
	KeyID int64
	// Balance is what the account can spend now, in wallet units.
	Balance int64
	// Paying reports whether the account has paid in more than was refunded.
	Paying bool
	Body   []byte
	// Ungated marks an account whose requests the gate lets through whatever
	// they ask for, and Refused is what the gate would have said to this one.
	Ungated bool
	Refused string
}

// NativeLimits are the limits an admission applies.
type NativeLimits struct {
	// Minimum is what an account needs to start a request, in wallet units.
	Minimum int64
	// UnpaidOutput is the max_tokens of an account that has never paid.
	UnpaidOutput int64
	// Counting marks a count_tokens request. It generates nothing and is not
	// charged, so the body is handed on as it came.
	Counting bool
	// Gate is what the native path refuses.
	Gate *Gate
}

// nativeGroups lists the groups that serve models to account $1 on the native
// path: the retail group of each model, and the exclusive groups listed for it
// that the account was granted. The grant is the gateway's own, the one its
// key authentication checks. That check is not run for a device key, so the
// grant is read here.
//
// nativeGroupUsable holds for a row r of them, joined to its group g, that a
// request can be served from. A group listed as exclusive counts only while
// the gateway still marks it so: one that was opened to everybody is the
// retail group's business. Where an account has both, its own group comes
// first: own descending, then the group id, so that the choice among several
// grants for one model is a fixed one.
const (
	nativeGroups = `SELECT x.model_id,x.group_id,true AS own FROM ob_native_exclusive_routes x
          JOIN user_allowed_groups l ON l.group_id=x.group_id AND l.user_id=$1
        UNION SELECT n.model_id,n.group_id,false FROM ob_native_routes n`
	nativeGroupUsable = `g.status='active' AND g.deleted_at IS NULL AND g.subscription_type='standard' AND (g.is_exclusive OR NOT r.own)`
)

// AdmitNative admits a device key request to the native gateway, which serves
// every account of the three tools, each on its protocol: Claude Code on
// messages, Codex on responses, and WorkBuddy on chat, its chat completions.
//
// A model of Claude Code or Codex that is not listed for the path is refused:
// there is no other path to serve it. A model of WorkBuddy that is not listed
// yet is left to the prepaid path, which served the tool before, so its models
// move here one by one as they are listed.
//
// A model is served from its retail group. An account that was granted an
// exclusive group that is listed for the model is served from that group
// instead, at its prices, and is served a model that has no retail group at
// all.
//
// It returns nil for a request the prepaid path keeps: such a model of
// WorkBuddy, and one of a binding that has a private route for the model. An
// account below the minimum is refused.
//
// The body is checked by the gate, which refuses what the gateway cannot
// charge for and lets the rest through.
//
// An account marked ungated in ob_native_accounts is an internal one that
// tries features before the gateway charges for them. The gate refuses it
// nothing, and what the gate would have said is kept with the request.
//
// A paying account keeps the output limit its client asked for. On the
// messages protocol an account that has never paid gets UnpaidOutput at most,
// written into the body.
func (s *Store) AdmitNative(ctx context.Context, d DeviceIdentity, protocol string, raw []byte, limits NativeLimits) (*NativeAdmission, error) {
	// The catalog lists the routes of WorkBuddy under the responses protocol,
	// which its prepaid requests are converted to.
	listed := protocol
	switch {
	case d.Tool == "claude_code" && protocol == "messages", d.Tool == "codex_cli" && protocol == "responses":
	case d.Tool == "workbuddy" && protocol == "chat":
		listed = "responses"
	default:
		return nil, nil
	}
	if limits.Gate == nil {
		return nil, errors.New("clientbridge: the native path has no gate")
	}
	out := &NativeAdmission{}
	obj, e := decodeObject(raw)
	if e != nil {
		return nil, e
	}
	if json.Unmarshal(obj["model"], &out.Model) != nil || out.Model == "" {
		return nil, fault(422, "invalid_model")
	}
	var stream bool
	if v := obj["stream"]; v != nil && json.Unmarshal(v, &stream) != nil {
		return nil, fault(422, "invalid_request")
	}
	var paid, grant int64
	var group, key sql.NullInt64
	var private bool
	// The catalog says which tools a model is offered to. Its protocol column
	// is a label for display and names both protocols for a model offered to
	// both tools, so it decides nothing here.
	//
	// A private route belongs to one binding and keeps its own budget, so a
	// binding that has one for this model is left on the prepaid path.
	e = s.db.QueryRowContext(ctx, `SELECT
      EXISTS(SELECT 1 FROM ob_tariff_versions t JOIN ob_effective_routes r ON r.tariff_version=t.version
        WHERE t.model=$2 AND t.protocol=$3 AND t.tool=$4 AND r.enabled AND t.effective_at<=now() AND t.rules->>'pilot_binding'=b.id::text),
      (SELECT r.group_id FROM (`+nativeGroups+`) r JOIN public_pricing_catalog c ON c.model_id=r.model_id AND c.status='published'
        JOIN groups g ON g.id=r.group_id
        WHERE r.model_id=$2 AND $4=ANY(c.tools) AND `+nativeGroupUsable+`
        ORDER BY r.own DESC,r.group_id LIMIT 1),
      COALESCE((SELECT a.ungated FROM ob_native_accounts a WHERE a.user_id=$1),false),
      COALESCE(w.available_paid,0),COALESCE(w.available_grant,0),b.api_key_id,
      (SELECT COALESCE(sum(o.amount_fen),0) FROM ob_topup_orders o WHERE o.user_id=$1 AND o.state IN ('credited','partially_refunded','refunded'))
      > (SELECT COALESCE(sum(f.amount_fen),0) FROM ob_refunds f JOIN ob_topup_orders o ON o.id=f.order_id WHERE o.user_id=$1 AND f.state<>'failed')
      FROM ob_device_bindings b LEFT JOIN ob_wallets w ON w.user_id=b.user_id WHERE b.id=$5 AND b.user_id=$1`,
		d.User, out.Model, listed, d.Tool, d.ID).Scan(&private, &group, &out.Ungated, &paid, &grant, &key, &out.Paying)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, fault(403, "invalid_device_key")
	}
	if e != nil {
		return nil, e
	}
	if private {
		return nil, nil
	}
	if !group.Valid {
		// The prepaid path serves a model of WorkBuddy until it is listed here.
		if d.Tool == "workbuddy" {
			return nil, nil
		}
		// A model of the other two tools would have nowhere else to go.
		return nil, fault(503, "route_unavailable")
	}
	out.GroupID = group.Int64
	// From here the request is the native gateway's to serve, and the gate
	// applies. A request that stays on the prepaid path is judged by the rules
	// of that path alone.
	out.Body = raw
	var thinking int64
	if !limits.Counting {
		if protocol == "responses" {
			if out.Body, e = dropClientMetadata(obj, raw); e != nil {
				return nil, e
			}
		}
		if e = limits.Gate.check(protocol, obj); e == nil && protocol == "messages" {
			thinking, e = thinkingBudget(obj["thinking"])
		}
		// An ungated account is refused only for a request that reads two
		// ways, since what the gateway itself writes into the body would not
		// hold for it. Whatever else the gate has against the request is kept
		// for the record, and the supplier decides.
		var refusal *Fault
		if e != nil && (!out.Ungated || !errors.As(e, &refusal) || refusal.Reason == "ambiguous_request") {
			return nil, e
		}
		if refusal != nil {
			if out.Refused = refusal.Detail; out.Refused == "" {
				out.Refused = refusal.Reason
			}
			// A budget that cannot be read counts as none.
			thinking, _ = thinkingBudget(obj["thinking"])
		}
	}
	// A debt on the paid balance counts against the grant: the next request is
	// refused until a top-up brings the sum back over the minimum.
	out.Balance = paid + grant
	if out.Balance < limits.Minimum {
		return nil, fault(402, "insufficient_budget")
	}
	// Stored responses keep customer content at the supplier and can be
	// referenced as input by a later request.
	if protocol == "responses" && !limits.Counting {
		if out.Body, e = sjson.SetBytes(out.Body, "store", false); e != nil {
			return nil, e
		}
	}
	// A chat completion is stored when the request asks for it. The field is
	// written only where the client sent it: a supplier that does not know the
	// field need not be sent one.
	if _, asked := obj["store"]; asked && protocol == "chat" {
		if out.Body, e = sjson.SetBytes(out.Body, "store", false); e != nil {
			return nil, e
		}
	}
	// Responses and chat completions are left as they are: Codex ends its turn
	// with an error when a reply stops at the limit, and a request without one
	// is estimated at the most the model may produce, which the cheaper models
	// there can afford.
	if !out.Paying && protocol == "messages" && !limits.Counting {
		if out.Body, e = limitOutput(out.Body, thinking, limits.UnpaidOutput); e != nil {
			return nil, e
		}
	}
	if out.KeyID = key.Int64; !key.Valid {
		if out.KeyID, e = s.nativeKey(ctx, d); e != nil {
			return nil, e
		}
	}
	// The device list shows when a binding was last used. The prepaid path
	// reads that from its holds, and this path has none. Losing the update
	// costs a stale timestamp, so it does not fail the request.
	_, _ = s.db.ExecContext(ctx, `UPDATE ob_device_bindings SET last_used_at=now() WHERE id=$1 AND (last_used_at IS NULL OR last_used_at<now()-interval '1 minute')`, d.ID)
	return out, nil
}

// limitOutput lowers max_tokens of a messages request to limit. Claude Code
// asks for the most its model can produce on every request, and at that the
// worst case of one request on the larger models is more than a trial grant
// holds. Claude Code carries on by itself when a reply stops at the limit.
//
// The limit written here is the one the admission estimate and the in-flight
// reservation read. The supplier is the one who enforces it.
func limitOutput(body []byte, thinking, limit int64) ([]byte, error) {
	if v := gjson.GetBytes(body, "max_tokens"); v.Type == gjson.Number && v.Int() > 0 && v.Int() <= limit {
		return body, nil
	}
	// A fixed thinking budget has to stay under max_tokens. Lowering the limit
	// to or below it would send the supplier a request it refuses.
	if thinking >= limit {
		return nil, fault(422, "unsupported_budget_profile")
	}
	return sjson.SetBytes(body, "max_tokens", limit)
}

// nativeKey returns the api_keys row of a device binding, creating it on the
// binding's first native request. The native gateway records usage against an
// api_keys row and deduplicates charges by it, so each binding needs its own.
// The row cannot be used to sign in: it is disabled, and its secret is random
// and kept nowhere else.
func (s *Store) nativeKey(ctx context.Context, d DeviceIdentity) (id int64, err error) {
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		var existing sql.NullInt64
		// A console key serves every tool, so the row is named after the
		// binding and not after the tool of its first request.
		var tool string
		// The new row refers to the account, so inserting it takes a key
		// share lock there. Revoke and rotate lock the account and then the
		// binding. Taking the account first keeps the two in the same order.
		var account int64
		e := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id=$1 FOR KEY SHARE`, d.User).Scan(&account)
		if errors.Is(e, sql.ErrNoRows) {
			return fault(403, "invalid_device_key")
		}
		if e != nil {
			return e
		}
		// The binding row serializes the first requests of one device.
		e = tx.QueryRowContext(ctx, `SELECT api_key_id,tool FROM ob_device_bindings WHERE id=$1 AND user_id=$2 AND state='active' FOR UPDATE`, d.ID, d.User).Scan(&existing, &tool)
		if errors.Is(e, sql.ErrNoRows) {
			return fault(403, "invalid_device_key")
		}
		if e != nil || existing.Valid {
			id = existing.Int64
			return e
		}
		secret := make([]byte, 24)
		if _, e = rand.Read(secret); e != nil {
			return e
		}
		// Accounts with a wallet cannot create gateway keys. This flag lasts
		// for the transaction and lets OneBridge write this one row.
		if _, e = tx.ExecContext(ctx, `SELECT set_config('onebridge.managed_key','on',true)`); e != nil {
			return e
		}
		e = tx.QueryRowContext(ctx, `INSERT INTO api_keys(user_id,key,name,status) VALUES ($1,$2,$3,'disabled') RETURNING id`,
			d.User, "ob-managed-"+hex.EncodeToString(secret), "OneBridge "+tool).Scan(&id)
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, `UPDATE ob_device_bindings SET api_key_id=$1 WHERE id=$2`, id, d.ID)
		return e
	})
	return id, err
}

// WalletBalance returns what an account can spend now, in wallet units. The
// native gateway reads it for every admission decision: a wallet changes with
// each charge, top-up and refund, and none of those refresh a cache.
func (s *Store) WalletBalance(ctx context.Context, user int64) (int64, error) {
	var units int64
	e := s.db.QueryRowContext(ctx, `SELECT available_paid+available_grant FROM ob_wallets WHERE user_id=$1`, user).Scan(&units)
	return units, e
}

// UngatedRequest is one request of an ungated account as the supplier
// answered it.
type UngatedRequest struct {
	User            int64
	Protocol, Model string
	// Refused is what the gate would have refused the request for, if anything.
	Refused string
	// Status is the status of the response, and Reported what the response
	// said about its usage and about the tools the supplier ran.
	Status   int
	Reported []byte
}

// RecordUngated keeps a request of an ungated account. The wallet was charged
// from the usage totals, which usage_logs holds. What is kept here shows what
// those totals leave out, so that it can be priced before the feature is
// opened to accounts that pay.
func (s *Store) RecordUngated(ctx context.Context, r UngatedRequest) error {
	_, e := s.db.ExecContext(ctx, `INSERT INTO ob_native_ungated_requests(user_id,protocol,model,refused,status,reported) VALUES ($1,$2,$3,NULLIF($4,''),$5,$6)`,
		r.User, r.Protocol, r.Model, r.Refused, r.Status, r.Reported)
	return e
}

// NativeExtras is what the response to a request says it used beyond the
// tokens the wallet is charged for. The supplier charges for each of these,
// and the retail price is set to cover them.
type NativeExtras struct {
	User int64
	// RequestID is the request ID of the client, if it gave one.
	RequestID       string
	Protocol, Model string
	// Searches are the web searches the supplier ran, CodeRuns the code it ran
	// in a container of its own, and OtherTools whatever else it ran.
	Searches, CodeRuns, OtherTools int64
	// SideInput and SideOutput are the tokens of model calls the supplier made
	// beside the one that answered.
	SideInput, SideOutput int64
	// Region is the region of a request that was not served at the global
	// price.
	Region string
	// Reported is what the numbers were read from.
	Reported []byte
}

// Any reports whether the response used anything beyond its tokens.
func (x NativeExtras) Any() bool {
	return x.Searches > 0 || x.CodeRuns > 0 || x.OtherTools > 0 || x.SideInput > 0 || x.SideOutput > 0 || x.Region != ""
}

// RecordExtras keeps what a request used beyond its tokens. Nothing is charged
// from it: the row is read next to the bill of the supplier.
func (s *Store) RecordExtras(ctx context.Context, x NativeExtras) error {
	_, e := s.db.ExecContext(ctx, `INSERT INTO ob_native_extras(user_id,request_id,protocol,model,searches,code_runs,other_tools,side_input_tokens,side_output_tokens,inference_geo,reported)
        VALUES ($1,NULLIF($2,''),$3,$4,$5,$6,$7,$8,$9,NULLIF($10,''),$11)`,
		x.User, x.RequestID, x.Protocol, x.Model, x.Searches, x.CodeRuns, x.OtherTools, x.SideInput, x.SideOutput, x.Region, x.Reported)
	return e
}
