//go:build integration

package clientbridge

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestSurfaceMigrationReplayAndLegacyOrders(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	_, err := s.db.Exec(`INSERT INTO ob_payment_channels VALUES('wechat_native','issuer','merchant',1,true);
 INSERT INTO ob_products(id,amount_fen,paid_units,enabled) VALUES('old-small',1000,1000000000,true),('old-medium',2000,2000000000,true);
 INSERT INTO ob_topup_orders(id,user_id,idempotency_key,product_id,method,issuer,merchant_ref,instance_id,amount_fen,paid_units,grant_units,state,expires_at)
 SELECT id,1,id,id,'wechat_native','issuer','merchant',1,amount_fen,paid_units,0,'credited',now() FROM ob_products WHERE id like 'old-%';
 UPDATE ob_products SET enabled=false WHERE amount_fen=2500`)
	require.NoError(t, err)
	before, err := s.BillingOrders(ctx, 1)
	require.NoError(t, err)
	require.Contains(t, string(before), "old-small")
	require.Contains(t, string(before), "old-medium")
	raw, err := migrations.FS.ReadFile("270_onebridge_surface_sync.sql")
	require.NoError(t, err)
	for i := 0; i < 2; i++ {
		_, err = s.db.Exec(string(raw))
		require.NoError(t, err)
	}
	after, err := s.BillingOrders(ctx, 1)
	require.NoError(t, err)
	require.JSONEq(t, string(before), string(after))
	for _, id := range []string{"old-small", "old-medium"} {
		_, err = s.CreateOrder(ctx, 1, uuid.NewString(), id, "wechat_native")
		require.Error(t, err)
	}
	products, err := s.Products(ctx)
	require.NoError(t, err)
	expected := []string{"2500", "5000", "10000", "20000", "50000", "100000"}
	require.Len(t, products, len(expected))
	for i, p := range products {
		require.Equal(t, expected[i], p.Fen)
		require.Contains(t, p.Methods, "wechat_native")
		order, err := s.CreateOrder(ctx, 1, uuid.NewString(), p.ID, "wechat_native")
		require.NoError(t, err)
		require.Equal(t, p.Fen, order.Order.Fen)
	}
}

func TestSurfaceNotificationReceipts(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	seedFunds(t, s, 1, 500000000, 499999999)
	seedFunds(t, s, 2, 500000000, 500000000)
	news := []Notification{{ID: "announcement-1", Category: "announcement"}, {ID: "desktop-1", Category: "update"}}
	list := func(user int64) []Notification {
		rows, err := s.Notifications(ctx, user, news)
		require.NoError(t, err)
		return rows
	}
	first := list(1)
	require.Len(t, first, 3)
	require.Equal(t, "balance", first[2].Category)
	require.Len(t, list(2), 2)
	require.NoError(t, s.AcknowledgeNotifications(ctx, 1, []string{first[0].ID}, false))
	require.True(t, list(1)[0].Read)
	require.False(t, list(1)[1].Read)
	require.False(t, list(2)[0].Read)
	all := []string{first[0].ID, first[1].ID, first[2].ID}
	require.NoError(t, s.AcknowledgeNotifications(ctx, 1, all, false))
	for _, v := range list(1) {
		require.True(t, v.Read)
	}
	require.NoError(t, s.AcknowledgeNotifications(ctx, 1, all, true))
	require.NoError(t, s.AcknowledgeNotifications(ctx, 1, all, false))
	require.Empty(t, list(1))
	require.Len(t, list(2), 2)
	news = append(news, Notification{ID: "announcement-2"})
	require.Len(t, list(1), 1)
}
