//go:build integration

package clientbridge

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

var storefrontFen = []string{"2500", "5000", "10000", "20000", "50000", "100000"}

// tenth asks for a 10% bonus on every tier, as an operator looking at a
// storefront without any bonus would.
func tenth() []TopupBonus {
	var out []TopupBonus
	for _, fen := range storefrontFen {
		out = append(out, TopupBonus{Fen: fen, BPS: 1000, Expected: "0"})
	}
	return out
}

func requireFault(t *testing.T, err error, status int, reason string, about ...any) {
	t.Helper()
	var f *Fault
	require.ErrorAs(t, err, &f, about...)
	require.Equal(t, Fault{Status: status, Reason: reason}, *f, about...)
}

func TestTopupOffersListTheStorefrontTiers(t *testing.T) {
	s := integrationStore(t)
	offers, err := s.TopupOffers(context.Background())
	require.NoError(t, err)
	require.Len(t, offers, len(storefrontFen))
	for i, o := range offers {
		fen, _ := strconv.ParseInt(storefrontFen[i], 10, 64)
		require.Equal(t, TopupOffer{Fen: storefrontFen[i], PaidUnits: strconv.FormatInt(fen*UnitsPerYuan/100, 10), BonusUnits: "0"}, o)
	}
}

// A bonus reaches the orders created after it is set. An order already open
// keeps what it was created with, and so does the storefront price.
func TestTopupBonusAppliesToNewOrdersOnly(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	_, err := s.db.Exec("INSERT INTO ob_payment_channels VALUES ('wechat_native','wx','fixture',1,true)")
	require.NoError(t, err)
	before, err := s.CreateOrder(ctx, 1, uuid.NewString(), "cny-100", "wechat_native")
	require.NoError(t, err)
	require.Equal(t, strconv.FormatInt(100*UnitsPerYuan, 10), before.Order.Units)

	offers, err := s.SetTopupBonus(ctx, tenth())
	require.NoError(t, err)
	require.Len(t, offers, len(storefrontFen))
	for i, o := range offers {
		fen, _ := strconv.ParseInt(storefrontFen[i], 10, 64)
		require.Equal(t, strconv.FormatInt(fen*UnitsPerYuan/1000, 10), o.BonusUnits, o.Fen)
	}
	listed, err := s.TopupOffers(ctx)
	require.NoError(t, err)
	require.Equal(t, offers, listed)

	products, err := s.Products(ctx)
	require.NoError(t, err)
	require.Equal(t, "10000", products[2].Fen)
	require.Equal(t, strconv.FormatInt(110*UnitsPerYuan, 10), products[2].Units)

	kept, err := s.Order(ctx, 1, before.Order.ID)
	require.NoError(t, err)
	require.Equal(t, before.Order.Units, kept.Units)

	after, err := s.CreateOrder(ctx, 2, uuid.NewString(), "cny-100", "wechat_native")
	require.NoError(t, err)
	require.Equal(t, "10000", after.Order.Fen)
	require.Equal(t, strconv.FormatInt(110*UnitsPerYuan, 10), after.Order.Units)
	id := after.Order.ID
	require.NoError(t, s.ReceivePayment(ctx, PaymentEvent{Schema: 1, Issuer: "wx", ID: "pay/" + id, Kind: "payment.succeeded", Merchant: "fixture",
		OrderID: id, Trade: "trade/" + id, Currency: "CNY", Fen: 10000, Occurred: time.Now().UTC()}))
	require.NoError(t, s.FulfillOrder(ctx, id))
	var paid, grant int64
	require.NoError(t, s.db.QueryRow("SELECT available_paid,available_grant FROM ob_wallets WHERE user_id=2").Scan(&paid, &grant))
	require.Equal(t, [2]int64{100 * UnitsPerYuan, 10 * UnitsPerYuan}, [2]int64{paid, grant})

	// Taking the bonus away again needs the operator to have seen the current one.
	cleared, err := s.SetTopupBonus(ctx, []TopupBonus{{Fen: "10000", BPS: 0, Expected: strconv.FormatInt(10*UnitsPerYuan, 10)}})
	require.NoError(t, err)
	require.Equal(t, "0", cleared[2].BonusUnits)
	require.Equal(t, strconv.FormatInt(20*UnitsPerYuan, 10), cleared[3].BonusUnits)
}

// Checkout accepts every enabled product of a storefront amount, so each one
// carries the bonus, rounded down from its own paid credit.
func TestTopupBonusCoversEveryProductOfAnAmount(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	_, err := s.db.Exec("INSERT INTO ob_products(id,amount_fen,paid_units,enabled) VALUES ('legacy-100',10000,10000000001,true),('retired-100',10000,10000000000,false)")
	require.NoError(t, err)
	_, err = s.SetTopupBonus(ctx, []TopupBonus{{Fen: "10000", BPS: 3333, Expected: "0"}})
	require.NoError(t, err)
	grants := map[string]int64{}
	rows, err := s.db.Query("SELECT id,grant_units FROM ob_products WHERE amount_fen=10000")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		var grant int64
		require.NoError(t, rows.Scan(&id, &grant))
		grants[id] = grant
	}
	require.NoError(t, rows.Err())
	require.Equal(t, map[string]int64{"cny-100": 3333000000, "legacy-100": 3333000000, "retired-100": 0}, grants)
}

func TestTopupBonusRefusals(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	one := func(fen string, bps int64, expected string) []TopupBonus {
		return []TopupBonus{{Fen: fen, BPS: bps, Expected: expected}}
	}
	for name, changes := range map[string][]TopupBonus{
		"nothing":    nil,
		"negative":   one("10000", -1, "0"),
		"too large":  one("10000", MaxBonusBPS+1, "0"),
		"same twice": append(one("10000", 1000, "0"), one("10000", 500, "0")...),
	} {
		_, err := s.SetTopupBonus(ctx, changes)
		requireFault(t, err, 422, "invalid_bonus", name)
	}
	_, err := s.SetTopupBonus(ctx, one("3000", 1000, "0"))
	requireFault(t, err, 422, "product_unavailable")

	// One stale line refuses the whole request.
	stale := append(one("2500", 1000, "0"), one("10000", 1000, "1")...)
	_, err = s.SetTopupBonus(ctx, stale)
	requireFault(t, err, 409, "bonus_changed")
	offers, err := s.TopupOffers(ctx)
	require.NoError(t, err)
	for _, o := range offers {
		require.Equal(t, "0", o.BonusUnits, o.Fen)
	}

	_, err = s.SetTopupBonus(ctx, one("10000", MaxBonusBPS, "0"))
	require.NoError(t, err)
}
