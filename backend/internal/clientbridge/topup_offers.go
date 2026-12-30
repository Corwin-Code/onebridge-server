package clientbridge

import (
	"context"
	"database/sql"
	"strconv"
)

// MaxBonusBPS is the largest top-up bonus the console can configure, as a share
// of the amount paid. It guards against a slipped digit; it is not a pricing rule.
const MaxBonusBPS = 5000

// TopupOffer is one storefront tier as the operator sees it: what the buyer
// pays for and the bonus credit added on top.
type TopupOffer struct {
	Fen        string `json:"amount_cny_fen"`
	PaidUnits  string `json:"paid_units"`
	BonusUnits string `json:"bonus_units"`
}

// TopupBonus sets one tier's bonus as a share of what is paid. Expected is the
// bonus the operator was looking at when deciding.
type TopupBonus struct {
	Fen      string `json:"amount_cny_fen"`
	BPS      int64  `json:"bonus_bps"`
	Expected string `json:"expected_bonus_units"`
}

type offerRow struct {
	id                 string
	fen, paid, granted int64
}

// The storefront shows one product per amount, yet checkout accepts any enabled
// product of that amount. The first row of an amount is the one buyers see.
func offerRows(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, lock bool) ([]offerRow, error) {
	query := `SELECT p.id,p.amount_fen,p.paid_units,p.grant_units FROM ob_products p WHERE ` + storefrontSQL + `
		ORDER BY p.amount_fen, (p.id = 'cny-' || p.amount_fen/100) DESC, p.id`
	if lock {
		query += " FOR UPDATE"
	}
	rows, err := q.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []offerRow
	for rows.Next() {
		var r offerRow
		if err = rows.Scan(&r.id, &r.fen, &r.paid, &r.granted); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func offers(rows []offerRow) []TopupOffer {
	out := []TopupOffer{}
	for i, r := range rows {
		if i > 0 && rows[i-1].fen == r.fen {
			continue
		}
		out = append(out, TopupOffer{Fen: strconv.FormatInt(r.fen, 10), PaidUnits: strconv.FormatInt(r.paid, 10), BonusUnits: strconv.FormatInt(r.granted, 10)})
	}
	return out
}

func (s *Store) TopupOffers(ctx context.Context) ([]TopupOffer, error) {
	rows, err := offerRows(ctx, s.db, false)
	return offers(rows), err
}

// SetTopupBonus changes what new orders receive. An order keeps the paid and
// bonus credit recorded when it was created, so open and settled orders are
// not affected.
func (s *Store) SetTopupBonus(ctx context.Context, changes []TopupBonus) (out []TopupOffer, err error) {
	if len(changes) == 0 || len(changes) > 16 {
		return nil, fault(422, "invalid_bonus")
	}
	wanted := map[string]TopupBonus{}
	for _, c := range changes {
		if _, twice := wanted[c.Fen]; twice || c.BPS < 0 || c.BPS > MaxBonusBPS {
			return nil, fault(422, "invalid_bonus")
		}
		wanted[c.Fen] = c
	}
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		rows, e := offerRows(ctx, tx, true)
		if e != nil {
			return e
		}
		shown := map[string]string{}
		for _, o := range offers(rows) {
			shown[o.Fen] = o.BonusUnits
		}
		for fen, c := range wanted {
			current, listed := shown[fen]
			if !listed {
				return fault(422, "product_unavailable")
			}
			if current != c.Expected {
				return fault(409, "bonus_changed")
			}
		}
		for i, r := range rows {
			c, changing := wanted[strconv.FormatInt(r.fen, 10)]
			if !changing {
				continue
			}
			// Round down, and never form the full product: it could overflow.
			rows[i].granted = r.paid/10000*c.BPS + r.paid%10000*c.BPS/10000
			if _, e = tx.ExecContext(ctx, "UPDATE ob_products SET grant_units=$1 WHERE id=$2", rows[i].granted, r.id); e != nil {
				return e
			}
		}
		out = offers(rows)
		return nil
	})
	return
}
