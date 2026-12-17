package clientbridge

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/lib/pq"
)

type Notification struct {
	ID        string    `json:"id"`
	Category  string    `json:"category"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Published time.Time `json:"published_at"`
	Read      bool      `json:"read"`
}

// Merge targeted announcements and optional release news with live account
// events. A reprice does not create a second "new model" for the same ID.
func (s *Store) Notifications(ctx context.Context, user int64, news []Notification) ([]Notification, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.model_id, coalesce(nullif(p.display_name,''),p.model_id),p.updated_at
 FROM public_pricing_catalog p WHERE p.status='published' AND `+callablePriceSQL)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, name string
		var published time.Time
		if err := rows.Scan(&id, &name, &published); err != nil {
			return nil, err
		}
		news = append(news, Notification{ID: fmt.Sprintf("model-%x", sha256.Sum256([]byte(id))), Category: "model", Title: "新模型上线", Content: name, Published: published})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// A new credit starts a new alert period. Polling or spending more during
	// the same low balance period never revives a dismissed reminder.
	var low bool
	var period string
	var changed time.Time
	err = s.db.QueryRowContext(ctx, `SELECT coalesce((SELECT available_paid+available_grant FROM ob_wallets WHERE user_id=$1),0)<1000000000,
 coalesce((SELECT id::text FROM ob_wallet_entries WHERE user_id=$1 AND kind IN ('topup','trial','adjustment','redemption') AND (available_paid_delta>0 OR available_grant_delta>0) ORDER BY id DESC LIMIT 1),'0'),
 coalesce((SELECT occurred_at FROM ob_wallet_entries WHERE user_id=$1 ORDER BY id DESC LIMIT 1),now())`, user).Scan(&low, &period, &changed)
	if err != nil {
		return nil, err
	}
	if low {
		news = append(news, Notification{ID: "balance-" + period, Category: "balance", Title: "余额偏低", Content: "可用余额已低于 ¥10，请及时充值。", Published: changed})
	}

	ids := make([]string, 0, len(news))
	for _, n := range news {
		ids = append(ids, n.ID)
	}
	receipts, err := s.db.QueryContext(ctx, `SELECT notice_id,hidden_at IS NOT NULL FROM ob_notification_receipts WHERE user_id=$1 AND notice_id=ANY($2)`, user, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer func() { _ = receipts.Close() }()
	states := make(map[string]bool)
	for receipts.Next() {
		var id string
		var hidden bool
		if err := receipts.Scan(&id, &hidden); err != nil {
			return nil, err
		}
		states[id] = hidden
	}
	if err := receipts.Err(); err != nil {
		return nil, err
	}
	visible := make([]Notification, 0, len(news))
	for _, n := range news {
		if hidden, read := states[n.ID]; !hidden {
			n.Read = n.Read || read
			visible = append(visible, n)
		}
	}
	return visible, nil
}

// Only IDs from the current viewer's visible list are passed in. A racing
// read cannot undo a dismissal. Future publications are unaffected.
func (s *Store) AcknowledgeNotifications(ctx context.Context, user int64, ids []string, hide bool) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO ob_notification_receipts(user_id,notice_id,hidden_at)
 SELECT $1,id,CASE WHEN $3 THEN now() END FROM unnest($2::text[]) id ORDER BY id
 ON CONFLICT(user_id,notice_id) DO UPDATE SET hidden_at=excluded.hidden_at
 WHERE excluded.hidden_at IS NOT NULL AND ob_notification_receipts.hidden_at IS NULL`, user, pq.Array(ids), hide)
	return err
}
