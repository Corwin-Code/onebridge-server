//go:build integration

package clientbridge

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func pilotFixture(t *testing.T, s *Store) PrivateRoute {
	t.Helper()
	_, err := s.db.Exec(`UPDATE ob_routes SET enabled=false;
 INSERT INTO groups(id,is_exclusive,model_allowlist) VALUES(10,true,'{"enabled":true,"models":["sample-1"]}');
 INSERT INTO user_allowed_groups VALUES(10,1);
 INSERT INTO accounts(id,schedulable,credentials,extra) VALUES(9,false,'{"api_key":"synthetic","base_url":"https://fixture.invalid"}','{"onebridge_private_only":true}');
 INSERT INTO account_groups VALUES(9,10);
 UPDATE ob_catalog_revision SET version=1;
 INSERT INTO public_pricing_catalog SELECT 'sample-'||n,'','{}',1,0.1,4,true,1,now() FROM generate_series(1,50) n;
 INSERT INTO ob_catalog_publications(version,published_by,entries) SELECT 1,NULL,jsonb_agg(to_jsonb(p)) FROM public_pricing_catalog p`)
	require.NoError(t, err)
	overhead := int64(32)
	return PrivateRoute{Group: 10, User: 1, Binding: testDevice(t, s, 1, "codex_cli").ID, Tool: "codex_cli", Model: "sample-1", Pricing: 1,
		Rules: NativeRules{Origin: "https://fixture.invalid", AccountID: 9, InputOverhead: &overhead, InputPerByte: 1, MaxInput: 8192,
			OutputPolicy: OutputPolicy{Maximum: 4096, MinimumToolCap: 4096}},
		Quote: PrivateQuote{Unit: "CNY", Exchange: "1", Input: "0.5", Read: "0.05", Output: "2", Write: "0", Evidence: strings.Repeat("a", 64)}}
}

func TestPrivateSnapshotIsolation(t *testing.T) {
	ctx := context.Background()
	s := integrationStore(t)
	p := pilotFixture(t, s)
	exec := func(q string) { t.Helper(); _, e := s.db.Exec(q); require.NoError(t, e) }
	site := func() {
		page, err := s.WebsiteCatalog(ctx)
		require.NoError(t, err)
		require.Len(t, page.Reference.Items, 50)
		require.Empty(t, page.Items)
		for _, id := range []int64{0, 1, 2} {
			routes, err := s.Routes(ctx, id)
			require.NoError(t, err)
			require.Empty(t, routes)
		}
	}
	site()
	a, e := ConfigurePrivateRoute(ctx, s.db, p, false)
	require.NoError(t, e)
	require.False(t, a.Installed)
	for range 2 {
		v, err := ConfigurePrivateRoute(ctx, s.db, p, true)
		require.NoError(t, err)
		require.True(t, v.Installed)
		require.Equal(t, a.Base, v.Base)
		require.False(t, v.Enabled)
	}
	work := p
	work.Tool = "workbuddy"
	_, e = ConfigurePrivateRoute(ctx, s.db, work, true)
	require.Error(t, e)
	work.Binding = testDevice(t, s, 1, "workbuddy").ID
	w, e := ConfigurePrivateRoute(ctx, s.db, work, true)
	require.NoError(t, e)
	require.NotEqual(t, w.Base, a.Base)
	var count int
	require.NoError(t, s.db.QueryRow("SELECT count(*) FROM ob_catalog_tariffs").Scan(&count))
	require.Equal(t, 2, count)
	exec(`UPDATE ob_routes SET enabled=true WHERE tariff_version LIKE 'private/%'`)
	site()
	// Losing the exclusive flag must not promote a pilot.
	exec("UPDATE groups SET is_exclusive=false WHERE id=10")
	site()
	_, e = ConfigurePrivateRoute(ctx, s.db, p, true)
	require.Error(t, e)
	exec("UPDATE groups SET is_exclusive=true WHERE id=10;INSERT INTO user_allowed_groups VALUES(10,2)")
	_, e = ConfigurePrivateRoute(ctx, s.db, p, true)
	require.Error(t, e)
	exec("DELETE FROM user_allowed_groups WHERE user_id=2;UPDATE accounts SET schedulable=true WHERE id=9")
	_, e = ConfigurePrivateRoute(ctx, s.db, p, true)
	require.Error(t, e)
	exec("UPDATE accounts SET schedulable=false WHERE id=9")
	seedPublicAccounts(t, s)
	exec(`INSERT INTO ob_tariff_versions SELECT 'public-'||n,1,'codex_cli','responses','sample-1','CNY',source_quote,1,1,
 CASE WHEN n=3 THEN retail_bands||retail_bands ELSE retail_bands END,
 '{"verified_account_id":90,"verified_origin":"https://public.invalid"}',now()
 FROM ob_tariff_versions CROSS JOIN generate_series(1,3) n WHERE version='c1';
 INSERT INTO ob_routes(tariff_version,enabled) SELECT 'public-'||n,n<>2 FROM generate_series(1,3)n`)
	_, e = s.PublishCatalog(ctx, 1, PricePublication{Expected: 1, Changes: []PriceChange{{"sample-1", true, "2.00", "0.20", "8.00"}}})
	require.NoError(t, e)
	var base string
	require.NoError(t, s.db.QueryRow("SELECT count(*),min(base_version) FROM ob_catalog_tariffs WHERE pricing_version=2").Scan(&count, &base))
	require.Equal(t, 1, count)
	require.Equal(t, "public-1", base)
	_, e = ConfigurePrivateRoute(ctx, s.db, p, true)
	require.Error(t, e)
	require.Error(t, DisablePrivateRoute(ctx, s.db, base))
	require.NoError(t, DisablePrivateRoute(ctx, s.db, a.Base))
	require.NoError(t, DisablePrivateRoute(ctx, s.db, w.Base))
	exec("UPDATE accounts SET status='disabled' WHERE id=90")
	site()
}

func TestPrivateManifestFailsClosed(t *testing.T) {
	s := integrationStore(t)
	p := pilotFixture(t, s)
	raw, e := json.Marshal(p)
	require.NoError(t, e)
	var parsed PrivateRoute
	require.NoError(t, DecodeOperatorInput(raw, &parsed))
	for _, suffix := range []string{`,"api_key":"forbidden"}`, `,"quote":{}}`, `}{}`} {
		require.Error(t, DecodeOperatorInput([]byte(string(raw[:len(raw)-1])+suffix), &parsed))
	}
	for _, mutate := range []func(*PrivateRoute){
		func(v *PrivateRoute) { v.Quote.Write = "0.1" },
		func(v *PrivateRoute) { v.Quote.Read = "" },
		func(v *PrivateRoute) { v.Quote.Evidence = "" },
		func(v *PrivateRoute) { v.Rules.Origin += "/v1" },
		func(v *PrivateRoute) { v.Rules.InputOverhead = nil },
		func(v *PrivateRoute) { v.Rules.Maximum = 8192 },
		func(v *PrivateRoute) { v.User = 3 },
		func(v *PrivateRoute) { v.Tool = "universal" },
	} {
		v := p
		mutate(&v)
		_, err := ConfigurePrivateRoute(context.Background(), s.db, v, true)
		require.Error(t, err)
	}
}
