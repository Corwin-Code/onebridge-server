//go:build integration

package clientbridge

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/testutil/onebridgefixture"
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestUnifiedPublishedPrices(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	// Replay the data step with a retired snapshot, a later price list and an
	// unrelated private draft. No billing route may result from this upgrade.
	_, err := s.db.Exec(`INSERT INTO public_pricing_catalog VALUES ('private','responses','{}',9,9,9,false,0,now()),
   ('m1','responses','{}',9,0,9,false,0,now());
 INSERT INTO ob_reference_price_publications(version,published_by,items)
 VALUES(1,1,'[{"model_id":"old","input_price_cny":"1","cache_read_price_cny":"1","output_price_cny":"1"}]');
 INSERT INTO ob_reference_price_publications(version,published_by,items)
 SELECT 2,1,jsonb_agg(jsonb_build_object('model_id','m'||n,'input_price_cny','2.10','cache_read_price_cny','0.00',
 'output_price_cny','8.50')) FROM generate_series(1,50) n`)
	require.NoError(t, err)
	raw, err := migrations.FS.ReadFile("266_onebridge_admin_v3.sql")
	require.NoError(t, err)
	_, step, ok := strings.Cut(string(raw), "WITH latest")
	require.True(t, ok)
	_, err = s.db.Exec("WITH latest" + step)
	require.NoError(t, err)
	page, err := s.PublicCatalog(ctx)
	require.NoError(t, err)
	require.Empty(t, page.Items)
	var snapshots int
	require.NoError(t, s.db.QueryRow("SELECT count(*) FROM ob_catalog_tariffs").Scan(&snapshots))
	require.Zero(t, snapshots)
	change := PricePublication{Expected: page.Version, Changes: []PriceChange{{"m1", true, "3.25", "0.15", "9.00"}, {"m2", false, "2.10", "0.00", "8.50"}}}
	v, err := s.PublishCatalog(ctx, 1, change)
	require.NoError(t, err)
	_, err = s.PublishCatalog(ctx, 1, change)
	wantFault(t, err, "price_version_changed")
	page, err = s.PublicCatalog(ctx)
	require.NoError(t, err)
	require.Empty(t, page.Items)
	seedPublicAccounts(t, s)
	_, err = s.db.Exec(`INSERT INTO ob_tariff_versions SELECT 'ref-route', group_id, 'codex_cli', 'responses', 'm1', 'CNY',
        '{"input_per_million":1,"cache_read_per_million":0.1,"output_per_million":4}',
        1,2,retail_bands,'{"verified_account_id":90,"verified_origin":"https://public.invalid"}',now() FROM ob_tariff_versions WHERE version='c1';
        INSERT INTO ob_routes(tariff_version,enabled) VALUES ('ref-route',true)`)
	require.NoError(t, err)
	live, err := s.PublicCatalog(ctx)
	require.NoError(t, err)
	require.Empty(t, live.Items)
	change.Expected = v
	_, err = s.PublishCatalog(ctx, 1, change)
	require.NoError(t, err)
	page, err = s.PublicCatalog(ctx)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Equal(t, "m1", page.Items[0].Model)
}

func TestOperatorInteractions(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	seedFunds(t, s, 1, 10*UnitsPerYuan, 0)
	_, err := s.db.Exec("UPDATE users SET email='user@example.test' WHERE id=1")
	require.NoError(t, err)
	_, err = s.SupportSend(ctx, SupportActor{User: 1, Source: "console"}, "", SupportInput{uuid.NewString(), "feedback"})
	require.NoError(t, err)
	box, err := s.SupportInbox(ctx, 0)
	require.NoError(t, err)
	require.Equal(t, "console", box[0].Source)
	require.Equal(t, "1000000000", *box[0].Available)
	id := box[0].ID
	require.NoError(t, s.SupportMark(ctx, id, 0, true))
	m := SupportInput{uuid.NewString(), "hello"}
	_, err = s.SupportSend(ctx, SupportActor{User: 3}, id, m)
	wantFault(t, err, "session_closed")
	page, err := s.Conversation(ctx, SupportActor{User: 1}, "", 0)
	require.NoError(t, err)
	require.Len(t, page.Messages, 1)
	require.Equal(t, "closed", page.Session.Status)
	require.Nil(t, page.Session.Available)
	require.NoError(t, s.SupportReopen(ctx, id))
	msg, err := s.SupportSend(ctx, SupportActor{User: 3}, id, m)
	require.NoError(t, err)
	require.NoError(t, s.SupportMark(ctx, id, 0, true))
	replay, err := s.SupportSend(ctx, SupportActor{User: 3}, id, m)
	require.NoError(t, err)
	require.Equal(t, msg.ID, replay.ID)
	guest := SupportActor{Visitor: strings.Repeat("a0", 32), Source: "/pricing"}
	_, err = s.SupportSend(ctx, guest, "", m)
	require.NoError(t, err)
	box, err = s.SupportInbox(ctx, 0)
	require.NoError(t, err)
	require.Equal(t, "/pricing", box[0].Source)
	require.Nil(t, box[0].Available)
	require.Equal(t, "closed", box[1].Status)
	codes, err := s.IssueCodes(ctx, 3, uuid.NewString(), CodeBatch{Kind: "redemption", Count: 2, FaceFen: 500, Note: "Event"})
	require.NoError(t, err)
	f := CodeFilter{Kind: "redemption", Query: "event"}
	list, err := s.SearchCodes(ctx, f)
	require.NoError(t, err)
	require.NotContains(t, string(list), codes[0])
	copied, err := s.CopyCodes(ctx, f, 0)
	require.NoError(t, err)
	require.ElementsMatch(t, codes, copied)
	f.Query = codes[0]
	copied, err = s.CopyCodes(ctx, f, 0)
	require.NoError(t, err)
	require.Equal(t, codes[:1], copied)
	_, err = s.RedeemCNY(ctx, 1, codes[0])
	require.NoError(t, err)
	_, err = s.CopyCodes(ctx, f, 0)
	wantFault(t, err, "code_unavailable")
}

func TestOperatorRevenue(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	report := func() map[string]any {
		raw, err := s.ConsoleOperations(ctx)
		require.NoError(t, err)
		var result map[string]any
		require.NoError(t, json.Unmarshal(raw, &result))
		return result
	}
	zero := report()
	require.Equal(t, "0", zero["cost_units"])
	require.Equal(t, "0", zero["gross_profit_units"])
	require.Len(t, zero["daily"], 7)
	require.Empty(t, zero["models"])
	_, err := s.db.Exec(`INSERT INTO ob_tariff_versions SELECT 'rev', group_id, 'codex_cli', 'responses', 'model-a','USD',
        '{"input_per_million":1,"cache_read_per_million":0.1,"output_per_million":4}',
        2,2,retail_bands,rules,now() FROM ob_tariff_versions WHERE version='c1';
        INSERT INTO ob_routes(tariff_version,enabled,trial_available) VALUES ('rev',true,true)`)
	require.NoError(t, err)
	onebridgefixture.PublishFixture(t, s.db, "model-a")
	seedFunds(t, s, 1, 10*UnitsPerYuan, UnitsPerYuan)
	device := testDevice(t, s, 1, "codex_cli")
	payload := digest("model-report")
	settle := func(m Metering) {
		id, e := s.Reserve(ctx, Admission{UserID: 1, BindingID: device.ID, RequestID: uuid.NewString(), TariffVersion: "rev", Hold: 5 * UnitsPerYuan, OutputCap: 4096, BodyHash: payload, EvidenceDeadline: time.Now().Add(time.Hour)})
		require.NoError(t, e)
		require.NoError(t, s.Dispatch(ctx, id, payload, 4096))
		require.NoError(t, s.Settle(ctx, id, &Receipt{Reference: id, RetailUnits: 4 * UnitsPerYuan, Metering: m}))
	}
	input, read, output := int64(1000000), int64(500000), int64(1000)
	settle(Metering{Input: &input, CacheRead: &read, Output: &output})
	res := report()
	require.Equal(t, "300000000", res["revenue_units"])
	require.Equal(t, "110800000", res["cost_units"])
	require.Equal(t, "189200000", res["gross_profit_units"])
	require.Len(t, res["models"], 1)
	settle(Metering{})
	res = report()
	require.Nil(t, res["cost_units"])
	require.Nil(t, res["gross_profit_units"])
}

func TestModelCatalogRetiresHistoricalImport(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	_, err := s.db.Exec(`INSERT INTO ob_reference_price_publications(version,published_by,items)
 SELECT 1,1,jsonb_agg(jsonb_build_object('model_id','retired-'||n,'input_price_cny','1.00','cache_read_price_cny','0.10',
 'output_price_cny','2.00')) FROM generate_series(1,50) n`)
	require.NoError(t, err)
	legacy, err := migrations.FS.ReadFile("266_onebridge_admin_v3.sql")
	require.NoError(t, err)
	_, step, ok := strings.Cut(string(legacy), "WITH latest")
	require.True(t, ok)
	_, err = s.db.Exec("WITH latest" + step)
	require.NoError(t, err)
	var count int
	require.NoError(t, s.db.QueryRow("SELECT count(*) FROM public_pricing_catalog WHERE is_public").Scan(&count))
	require.Equal(t, 50, count)
	upgrade, err := migrations.FS.ReadFile("269_onebridge_model_catalog.sql")
	require.NoError(t, err)
	_, step, ok = strings.Cut(string(upgrade), "UPDATE public_pricing_catalog")
	require.True(t, ok)
	step, _, ok = strings.Cut(step, ";")
	require.True(t, ok)
	_, err = s.db.Exec("UPDATE public_pricing_catalog" + step)
	require.NoError(t, err)
	require.NoError(t, s.db.QueryRow("SELECT count(*) FROM public_pricing_catalog WHERE deleted_at IS NOT NULL AND NOT is_public").Scan(&count))
	require.Equal(t, 50, count)
	list, err := s.Models(ctx)
	require.NoError(t, err)
	require.Empty(t, list.Items)
	prices, err := s.PublicCatalog(ctx)
	require.NoError(t, err)
	require.Empty(t, prices.Items)
	require.NoError(t, s.db.QueryRow("SELECT count(*) FROM ob_catalog_publications").Scan(&count))
	require.Equal(t, 1, count)
}
