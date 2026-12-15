//go:build integration

package clientbridge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func pilotBudget(versions ...RouteCheck) PilotBudget {
	scale := 8
	b := PilotBudget{Campaign: uuid.NewString(), Approval: strings.Repeat("b", 64), HardLimit: true,
		Starts: time.Now().Add(-time.Minute), Ends: time.Now().Add(time.Hour), Posts: 4,
		Total: 4000000, Account: 4000000, FiveHour: 4000000, SevenDay: 4000000}
	for _, v := range versions {
		b.Lanes = append(b.Lanes, PilotLane{Base: v.Base, Posts: 2, PerPost: 1000000, Scale: &scale, Trial: true})
	}
	return b
}

func stagePair(t *testing.T, s *Store) (PrivateRoute, PrivateRoute, PilotBudget) {
	t.Helper()
	ctx := context.Background()
	c := pilotFixture(t, s)
	w := c
	w.Tool = "workbuddy"
	w.Binding = testDevice(t, s, 1, w.Tool).ID
	a, err := ConfigurePrivateRoute(ctx, s.db, c, true)
	require.NoError(t, err)
	b, err := ConfigurePrivateRoute(ctx, s.db, w, true)
	require.NoError(t, err)
	return c, w, pilotBudget(a, b)
}

func preparePilot(s *Store, p PrivateRoute) (NativeRequest, error) {
	raw := []byte(`{"model":"sample-1","input":"hello","max_output_tokens":64}`)
	if p.Tool == "workbuddy" {
		var err error
		raw, _, err = WorkBuddyRequest([]byte(`{"model":"sample-1","messages":[{"role":"user","content":"hello"}],"max_completion_tokens":64}`))
		if err != nil {
			return NativeRequest{}, err
		}
	}
	return s.PrepareNative(context.Background(), DeviceIdentity{User: p.User, ID: p.Binding, Tool: p.Tool}, "responses", raw)
}
func sendPilot(s *Store, n NativeRequest) error {
	h := sha256.Sum256(n.Body)
	return s.Dispatch(context.Background(), n.ID, h[:], n.Cap)
}

func completePilot(t *testing.T, s *Store, n NativeRequest, tool string) PilotStatement {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, s.RecordPilotTransport(ctx, n.ID, 200, "ref"))
	m := NewMeter(n, time.Now())
	require.NoError(t, m.JSON([]byte(`{"object":"response","id":"resp_`+n.ID+`","model":"sample-1","status":"completed",
 "usage":{"input_tokens":100,"input_tokens_details":{"cached_tokens":60},"output_tokens":10}}`)))
	proof, err := m.Receipt()
	require.NoError(t, err)
	require.EqualValues(t, 8600, proof.RetailUnits)
	require.NoError(t, s.Settle(ctx, n.ID, proof))
	require.NoError(t, s.Settle(ctx, n.ID, proof))
	var id string
	require.NoError(t, s.db.QueryRow(`SELECT attempt_id FROM ob_pilot_attempts WHERE reservation_id=$1`, n.ID).Scan(&id))
	in, read, write, out := int64(100), int64(60), int64(0), int64(10)
	return PilotStatement{Attempt: id, Request: n.RequestID, Account: 9, SupplierRequest: "ref", Statement: uuid.NewString(), Response: proof.Reference,
		Model: n.Model, Tool: tool, Version: n.Version, Currency: "CNY", Amount: "0.00004300", Input: &in, Read: &read, Write: &write, Output: &out}
}

func TestPrivatePerPostReconciliation(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	c, w, b := stagePair(t, s)
	seedFunds(t, s, 1, 0, UnitsPerYuan)
	b.Total = 2000000
	b.Account = 2000000
	require.NoError(t, ArmPilot(ctx, s.db, b))
	require.Error(t, ArmPilot(ctx, s.db, b))
	for _, id := range []int64{0, 2} {
		routes, err := s.Routes(ctx, id)
		require.NoError(t, err)
		require.Empty(t, routes)
	}
	page, e := s.WebsiteCatalog(ctx)
	require.NoError(t, e)
	require.Len(t, page.Reference.Items, 50)
	require.Empty(t, page.Items)
	denied := c
	denied.Binding = w.Binding
	_, e = preparePilot(s, denied)
	require.Error(t, e)
	readOperations := func() map[string]any {
		raw, err := s.ConsoleOperations(ctx)
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, json.Unmarshal(raw, &out))
		return out
	}
	var csv bytes.Buffer
	for _, p := range []PrivateRoute{c, w} {
		n, err := preparePilot(s, p)
		require.NoError(t, err)
		require.EqualValues(t, 64, n.Cap)
		_, err = preparePilot(s, c)
		wantFault(t, err, "concurrency_limited")
		require.Error(t, s.Dispatch(ctx, n.ID, digest("changed"), 64))
		require.Error(t, s.Dispatch(ctx, n.ID, digest(string(n.Body)), 63))
		require.NoError(t, sendPilot(s, n))
		require.Error(t, sendPilot(s, n))
		statement := completePilot(t, s, n, p.Tool)
		for _, mutate := range []func(*PilotStatement){
			func(x *PilotStatement) { x.Amount = "0.00004301" },
			func(x *PilotStatement) { x.Response = "unknown" },
			func(x *PilotStatement) { x.Write = nil },
			func(x *PilotStatement) { x.Request = uuid.NewString() },
			func(x *PilotStatement) { x.SupplierRequest = "wrong" },
			func(x *PilotStatement) { x.Currency = "USD" },
			func(x *PilotStatement) { x.Tool = "other" },
		} {
			bad := statement
			mutate(&bad)
			_, err = ReconcilePilot(ctx, s.db, bad, true)
			require.Error(t, err)
		}
		before := readOperations()
		require.Nil(t, before["cost_units"])
		require.Nil(t, before["gross_profit_units"])
		match, err := ReconcilePilot(ctx, s.db, statement, false)
		require.NoError(t, err)
		require.False(t, match.Recorded)
		require.EqualValues(t, 8600, match.Retail)
		require.EqualValues(t, 4300, match.Cost)
		match, err = ReconcilePilot(ctx, s.db, statement, true)
		require.NoError(t, err)
		require.True(t, match.Recorded)
		statement.Amount = "0.000043"
		_, err = ReconcilePilot(ctx, s.db, statement, true)
		require.NoError(t, err)
		statement.Statement = uuid.NewString()
		_, err = ReconcilePilot(ctx, s.db, statement, true)
		require.Error(t, err)
		csv.Reset()
		require.NoError(t, s.ExportUsage(ctx, 1, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), &csv))
		require.Contains(t, csv.String(), n.RequestID+","+p.Tool+",sample-1,"+n.Version+",settled,8600,0.00008600")
	}
	n, e := preparePilot(s, c)
	require.NoError(t, e)
	wantFault(t, sendPilot(s, n), "private_budget_unavailable")
	require.NoError(t, s.Settle(ctx, n.ID, nil))
	summary, e := s.Summary(ctx, 1)
	require.NoError(t, e)
	require.Equal(t, "0", summary.Held)
	require.Equal(t, "99982800", summary.Available)
	after := readOperations()
	require.Equal(t, "8600", after["cost_units"])
	require.Equal(t, "0", after["revenue_units"])
	require.Equal(t, "-8600", after["gross_profit_units"])
	var count int
	require.NoError(t, s.db.QueryRow("SELECT count(*) FROM ob_pilot_matches").Scan(&count))
	require.Equal(t, 2, count)
	rows, e := PilotAudit(ctx, s.db, b.Lanes[0].Base)
	require.NoError(t, e)
	require.Contains(t, string(rows), `"matched": true`)
	require.NotContains(t, string(rows), "synthetic")
	require.NotContains(t, string(rows), "hello")
	require.NotContains(t, string(rows), "source_quote")
	_, e = s.db.Exec("UPDATE ob_pilot_attempts SET slot_units=1")
	require.Error(t, e)
}

func TestPrivateCrossInstanceDispatch(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	c, w, b := stagePair(t, s)
	seedFunds(t, s, 1, 50*UnitsPerYuan, 0)
	require.NoError(t, ArmPilot(ctx, s.db, b))
	result := make(chan error, 2)
	first, err := preparePilot(s, c)
	require.NoError(t, err)
	second, err := preparePilot(s, w)
	require.NoError(t, err)
	for _, n := range []NativeRequest{first, second} {
		go func() { result <- sendPilot(&Store{db: s.db}, n) }()
	}
	one, two := <-result, <-result
	require.NotEqual(t, one == nil, two == nil)
	if one != nil {
		wantFault(t, one, "private_budget_unavailable")
	}
	if two != nil {
		wantFault(t, two, "private_budget_unavailable")
	}
	var sent string
	require.NoError(t, s.db.QueryRow("SELECT reservation_id FROM ob_pilot_attempts").Scan(&sent))
	require.NoError(t, s.MarkUncertain(ctx, sent))
	n, e := preparePilot(s, c)
	require.NoError(t, e)
	wantFault(t, sendPilot(s, n), "private_budget_unavailable")
}

func TestPrivateWindowAndEvidence(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	c, _, b := stagePair(t, s)
	seedFunds(t, s, 1, UnitsPerYuan, 0)
	b.Ends = time.Now().Add(-time.Second)
	require.Error(t, ArmPilot(ctx, s.db, b))
	b.Ends = time.Now().Add(time.Hour)
	b.HardLimit = false
	require.Error(t, ArmPilot(ctx, s.db, b))
	b.HardLimit = true
	b.Lanes[0].PerPost = 1
	require.NoError(t, ArmPilot(ctx, s.db, b))
	n, err := preparePilot(s, c)
	require.NoError(t, err)
	wantFault(t, sendPilot(s, n), "private_budget_unavailable")
	_, err = s.db.Exec(`UPDATE accounts SET credentials=jsonb_set(credentials,'{api_key}','"changed"') WHERE id=9`)
	require.NoError(t, err)
	_, err = s.PrivateSendKey(ctx, n.ID)
	require.Error(t, err)
	require.Error(t, sendPilot(s, n))
}

func TestPrivateStopOnExcess(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	c, w, b := stagePair(t, s)
	seedFunds(t, s, 1, UnitsPerYuan, 0)
	require.NoError(t, ArmPilot(ctx, s.db, b))
	n, e := preparePilot(s, c)
	require.NoError(t, e)
	require.NoError(t, sendPilot(s, n))
	excessive := n.Cap + 1
	wantFault(t, s.Settle(ctx, n.ID, &Receipt{Reference: "bad", RetailUnits: 2 * UnitsPerYuan, Metering: Metering{Output: &excessive}}), "settlement_conflict")
	var active int
	var limited bool
	require.NoError(t, s.db.QueryRow("SELECT state='pending_evidence' AND captured_units IS NULL AND evidence_anomaly IS NOT NULL FROM ob_reservations WHERE id=$1", n.ID).Scan(&limited))
	require.True(t, limited)
	require.NoError(t, s.db.QueryRow("SELECT count(*) FROM ob_routes WHERE enabled").Scan(&active))
	require.Zero(t, active)
	_, e = preparePilot(s, w)
	require.Error(t, e)
	_, e = s.db.Exec("UPDATE ob_reservations SET deadline=now()-interval '1 second' WHERE id=$1", n.ID)
	require.NoError(t, e)
	require.NoError(t, s.ReleaseExpired(ctx, 10))
	summary, e := s.Summary(ctx, 1)
	require.NoError(t, e)
	require.Equal(t, "100000000", summary.Available)
	require.Equal(t, "0", summary.Held)
	require.NoError(t, s.db.QueryRow("SELECT captured_units=0 AND evidence_anomaly IS NOT NULL FROM ob_reservations WHERE id=$1", n.ID).Scan(&limited))
	require.True(t, limited)
}

func TestPrivateAmountPrecision(t *testing.T) {
	s := integrationStore(t)
	// 0.5 per million times one token, rounded at six decimals.
	for _, v := range []struct {
		scale int
		ceil  bool
		want  string
	}{
		{6, false, "0.000001000000"}, {5, false, "0.000000000000"}, {5, true, "0.000010000000"}, {12, true, "0.000000500000"},
	} {
		var actual string
		require.NoError(t, s.db.QueryRow(`SELECT ob_pilot_cost('{"input_per_million":0.5,"cache_read_per_million":0.1,"output_per_million":1}',1,0,0,$1,$2)::numeric(20,12)::text`, v.scale, v.ceil).Scan(&actual))
		require.Equal(t, v.want, actual)
	}
}

func TestPrivateRepriceBeforeSend(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	c, _, b := stagePair(t, s)
	seedFunds(t, s, 1, UnitsPerYuan, 0)
	require.NoError(t, ArmPilot(ctx, s.db, b))
	n, e := preparePilot(s, c)
	require.NoError(t, e)
	_, e = s.PublishCatalog(ctx, 3, PricePublication{Expected: 1, Changes: []PriceChange{{"sample-1", true, "2.00", "0.20", "8.00"}}})
	require.NoError(t, e)
	require.Error(t, sendPilot(s, n))
	require.NoError(t, s.Settle(ctx, n.ID, nil))
	summary, e := s.Summary(ctx, 1)
	require.NoError(t, e)
	require.Equal(t, "100000000", summary.Available)
}
