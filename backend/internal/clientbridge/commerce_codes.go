package clientbridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
)

type CodeBatch struct {
	Kind        string     `json:"kind"`
	Count       int        `json:"count"`
	FaceFen     int64      `json:"face_fen"`
	DiscountBPS int        `json:"discount_bps"`
	Note        string     `json:"note"`
	Expires     *time.Time `json:"expires_at"`
}

func (s *Store) IssueCodes(ctx context.Context, operator int64, operation string, in CodeBatch) ([]string, error) {
	if _, err := uuid.Parse(operation); err != nil {
		return nil, fault(400, "invalid_operation")
	}
	in.Note = strings.TrimSpace(in.Note)
	if in.Count < 1 || in.Count > 100 || utf8.RuneCountInString(in.Note) > 200 ||
		(in.Kind != "redemption" && in.Kind != "coupon") ||
		(in.Kind == "redemption" && (in.FaceFen < 1 || in.FaceFen > 100000000 || in.DiscountBPS != 0)) ||
		(in.Kind == "coupon" && (in.DiscountBPS < 1 || in.DiscountBPS > 9999 || in.FaceFen != 0)) {
		return nil, fault(422, "invalid_code_batch")
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	codes := []string{}
	err = s.transaction(ctx, func(tx *sql.Tx) (txErr error) {
		var batch int64
		err := tx.QueryRowContext(ctx, `INSERT INTO ob_console_code_batches(operator_id,operation_id,request_hash) VALUES($1,$2,$3)
			ON CONFLICT DO NOTHING RETURNING id`, operator, operation, digest(string(raw))).Scan(&batch)
		if errors.Is(err, sql.ErrNoRows) {
			var same bool
			err = tx.QueryRowContext(ctx, "SELECT id,request_hash=$3 FROM ob_console_code_batches WHERE operator_id=$1 AND operation_id=$2", operator, operation, digest(string(raw))).Scan(&batch, &same)
			if err != nil {
				return err
			}
			if !same {
				return fault(409, "operation_conflict")
			}
			rows, err := tx.QueryContext(ctx, `SELECT code FROM (SELECT id,code FROM redeem_codes WHERE ob_batch_id=$1 UNION ALL
				SELECT id,code FROM promo_codes WHERE ob_batch_id=$1) b ORDER BY id`, batch)
			if err != nil {
				return err
			}
			defer func() { txErr = errors.Join(txErr, rows.Close()) }()
			for rows.Next() {
				var code string
				if err = rows.Scan(&code); err != nil {
					return err
				}
				codes = append(codes, code)
			}
			return rows.Err()
		}
		if err != nil {
			return err
		}
		if in.Expires != nil && !in.Expires.After(time.Now()) {
			return fault(422, "invalid_expiry")
		}
		for i := 0; i < in.Count; i++ {
			random, err := service.GenerateRedeemCode()
			if err != nil {
				return err
			}
			code := "OBR-" + strings.ToUpper(random[:28])
			if in.Kind == "redemption" {
				_, err = tx.ExecContext(ctx, `INSERT INTO redeem_codes(code,type,value,status,ob_face_fen,ob_batch_id,notes,expires_at)
					VALUES($1,'onebridge_cny',0,'unused',$2,$3,$4,$5)`, code, in.FaceFen, batch, in.Note, in.Expires)
			} else {
				code = "OBP-" + strings.ToUpper(random[:28])
				_, err = tx.ExecContext(ctx, `INSERT INTO promo_codes(code,bonus_amount,max_uses,status,ob_discount_bps,ob_batch_id,notes,expires_at)
					VALUES($1,0,1,'active',$2,$3,$4,$5)`, code, in.DiscountBPS, batch, in.Note, in.Expires)
			}
			if err != nil {
				return err
			}
			codes = append(codes, code)
		}
		return nil
	})
	return codes, err
}

const consoleCodeRows = `SELECT r.id,'redemption' kind,r.code,right(r.code,6) suffix,COALESCE(r.ob_face_fen,v.credited_units::numeric/1000000) face_fen,
	NULL::int discount_bps,r.notes note,r.expires_at,r.created_at,
	CASE WHEN r.status='used' THEN 'used' WHEN r.status<>'unused' THEN 'void' WHEN r.expires_at<=now() THEN 'expired' ELSE 'unused' END state
	FROM redeem_codes r LEFT JOIN ob_redeem_valuations v ON v.redeem_id=r.id WHERE r.type='onebridge_cny'
	UNION ALL SELECT c.id,'coupon',c.code,right(c.code,6),NULL::bigint,c.ob_discount_bps,c.notes,c.expires_at,c.created_at,
	CASE WHEN c.used_count>0 THEN 'used' WHEN o.id IS NOT NULL THEN 'reserved' WHEN c.status<>'active' THEN 'void'
	WHEN c.expires_at<=now() THEN 'expired' ELSE 'unused' END FROM promo_codes c LEFT JOIN ob_topup_orders o ON o.coupon_id=c.id WHERE c.ob_discount_bps IS NOT NULL`

func (s *Store) ListCodes(ctx context.Context, kind, state string, offset int) (json.RawMessage, error) {
	return s.SearchCodes(ctx, CodeFilter{Kind: kind, State: state, Offset: offset})
}

type CodeFilter struct {
	Kind   string `json:"kind"`
	State  string `json:"state"`
	Query  string `json:"query"`
	Offset int    `json:"offset"`
}

func (f CodeFilter) validate() error {
	if (f.Kind != "redemption" && f.Kind != "coupon") || f.Offset < 0 || f.Offset > 1000000 || utf8.RuneCountInString(f.Query) > 200 || strings.ContainsRune(f.Query, 0) {
		return fault(422, "invalid_filter")
	}
	switch f.State {
	case "", "unused", "used", "expired", "void", "reserved":
		return nil
	}
	return fault(422, "invalid_filter")
}

const filteredCodes = `WITH entries AS (` + consoleCodeRows + `), filtered AS (
    SELECT * FROM entries WHERE kind=$1 AND ($2='' OR state=$2)
      AND ($3='' OR strpos(lower(code),lower($3))>0 OR strpos(lower(note),lower($3))>0)
) `

func (s *Store) SearchCodes(ctx context.Context, f CodeFilter) (json.RawMessage, error) {
	if err := f.validate(); err != nil {
		return nil, err
	}
	var raw []byte
	err := s.db.QueryRowContext(ctx, filteredCodes+`
        SELECT jsonb_build_object('total',(SELECT count(*) FROM filtered),
           'unused',(SELECT count(*) FROM filtered WHERE state='unused'),
           'items',COALESCE((SELECT jsonb_agg(to_jsonb(page)-'code' ORDER BY id DESC)
        FROM (SELECT * FROM filtered ORDER BY id DESC LIMIT 50 OFFSET $4) page),'[]'::jsonb))`,
		f.Kind, f.State, strings.TrimSpace(f.Query), f.Offset).Scan(&raw)
	return raw, err
}

// Only explicit operator copy actions may read unmasked usable codes. Repeat
// the eligibility check here, even if a stale list still showed an unused code.
func (s *Store) CopyCodes(ctx context.Context, f CodeFilter, id int64) ([]string, error) {
	if err := f.validate(); err != nil {
		return nil, err
	}
	if id < 0 || (f.State != "" && f.State != "unused") {
		return nil, fault(422, "invalid_filter")
	}
	rows, err := s.db.QueryContext(ctx, filteredCodes+`SELECT code FROM filtered WHERE state='unused'
       AND ($4::bigint=0 OR id=$4) ORDER BY id DESC`, f.Kind, f.State, strings.TrimSpace(f.Query), id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	codes := []string{}
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return nil, err
		}
		codes = append(codes, code)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(codes) == 0 {
		return nil, fault(409, "code_unavailable")
	}
	return codes, nil
}

func (s *Store) VoidCode(ctx context.Context, kind string, id int64) error {
	if id < 1 || (kind != "redemption" && kind != "coupon") {
		return fault(422, "invalid_code")
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var result sql.Result
		var err error
		if kind == "redemption" {
			result, err = tx.ExecContext(ctx, `UPDATE redeem_codes SET status='void' WHERE id=$1 AND type='onebridge_cny'
				AND status IN ('unused','void') AND (expires_at IS NULL OR expires_at>now())`, id)
		} else {
			var status string
			err = tx.QueryRowContext(ctx, "SELECT status FROM promo_codes WHERE id=$1 AND ob_discount_bps IS NOT NULL FOR UPDATE", id).Scan(&status)
			if err != nil {
				return queryError(err)
			}
			result, err = tx.ExecContext(ctx, `UPDATE promo_codes SET status='disabled' WHERE id=$1 AND used_count=0
				AND (expires_at IS NULL OR expires_at>now()) AND NOT EXISTS(SELECT 1 FROM ob_topup_orders WHERE coupon_id=$1)`, id)
		}
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err == nil && n == 0 {
			return fault(409, "code_unavailable")
		}
		return err
	})
}

type Redemption struct {
	Entry           int64 `json:"entry_id"`
	Units           int64 `json:"credited_units,string"`
	AlreadyCredited bool  `json:"already_credited,omitempty"`
}

func (s *Store) RedeemCNY(ctx context.Context, user int64, code string) (Redemption, error) {
	var out Redemption
	code = strings.TrimSpace(code)
	if strings.HasPrefix(strings.ToUpper(code), "OBR-") {
		code = strings.ToUpper(code)
	}
	if code == "" || len(code) > 32 {
		return out, fault(422, "code_unavailable")
	}
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		if err := enroll(ctx, tx, user); err != nil {
			return err
		}
		var r service.RedeemCode
		err := tx.QueryRowContext(ctx, `SELECT r.id,r.status,r.used_by,r.expires_at,COALESCE(r.ob_face_fen*1000000,v.credited_units)
			FROM redeem_codes r LEFT JOIN ob_redeem_valuations v ON v.redeem_id=r.id
			WHERE r.code=$1 AND r.type='onebridge_cny' AND (r.ob_face_fen IS NOT NULL OR v.redeem_id IS NOT NULL)
			FOR UPDATE OF r`, code).Scan(&r.ID, &r.Status, &r.UsedBy, &r.ExpiresAt, &out.Units)
		if errors.Is(err, sql.ErrNoRows) {
			return fault(422, "code_unavailable")
		}
		if err != nil {
			return err
		}
		replay := r.IsUsed() && r.UsedBy != nil && *r.UsedBy == user
		out.AlreadyCredited = replay
		if !replay && !r.CanUse() {
			return fault(409, "code_unavailable")
		}
		if !replay {
			_, err = tx.ExecContext(ctx, "UPDATE redeem_codes SET status='used',used_by=$2,used_at=now() WHERE id=$1", r.ID, user)
			if err != nil {
				return err
			}
		}
		out.Entry, err = credit(ctx, tx, user, "redemption", fmt.Sprintf("redemption/%d", r.ID), 0, out.Units)
		return err
	})
	return out, err
}

func (s *Store) RedemptionHistory(ctx context.Context, user int64, before int64) (json.RawMessage, error) {
	if before < 0 {
		return nil, fault(422, "invalid_cursor")
	}
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(jsonb_agg(to_jsonb(row) ORDER BY id DESC),'[]') FROM
	(SELECT id,kind,available_grant_delta::text credited_units,occurred_at FROM ob_wallet_entries
	WHERE user_id=$1 AND kind='redemption' AND ($2::bigint=0 OR id<$2) ORDER BY id DESC LIMIT 50) row`, user, before).Scan(&raw)
	return raw, err
}
