//go:build integration

package clientbridge

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/testutil/onebridgefixture"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestPortalConversations(t *testing.T) {
	db := onebridgefixture.Database(t)
	s := &Store{db: db}
	ctx := context.Background()
	_, e := db.Exec("UPDATE users SET role='admin' WHERE id=3;INSERT INTO ob_console_operator(user_id) VALUES(3);UPDATE users SET email='member@example.test' WHERE id=1")
	require.NoError(t, e)
	for _, id := range []int64{1, 3} {
		ok, e := s.IsConsoleOperator(ctx, id)
		require.NoError(t, e)
		require.Equal(t, id == 3, ok)
	}
	guest := SupportActor{Visitor: strings.Repeat("a0", 32)}
	different := SupportActor{Visitor: strings.Repeat("b1", 32)}
	in := SupportInput{uuid.NewString(), "Setup question"}
	original, e := s.SupportSend(ctx, guest, "", in)
	require.NoError(t, e)
	replay, e := s.SupportSend(ctx, guest, "", in)
	require.NoError(t, e)
	require.Equal(t, original.ID, replay.ID)
	inbox, e := s.SupportInbox(ctx, 0)
	require.NoError(t, e)
	require.Len(t, inbox, 1)
	id := inbox[0].ID
	require.Equal(t, 1, inbox[0].Unread)
	for _, a := range []SupportActor{different, {User: 1}} {
		page, e := s.Conversation(ctx, a, "", 0)
		require.NoError(t, e)
		require.Nil(t, page.Session)
		require.Empty(t, page.Messages)
	}
	_, e = s.SupportSend(ctx, guest, "", SupportInput{uuid.NewString(), "Second question"})
	require.NoError(t, e)
	require.NoError(t, s.SupportMark(ctx, id, original.ID, false))
	inbox, e = s.SupportInbox(ctx, 0)
	require.NoError(t, e)
	require.Equal(t, 1, inbox[0].Unread)
	reply, e := s.SupportSend(ctx, SupportActor{User: 3}, id, SupportInput{uuid.NewString(), "Reply"})
	require.NoError(t, e)
	page, e := s.Conversation(ctx, guest, "", original.ID)
	require.NoError(t, e)
	require.Len(t, page.Messages, 2)
	require.Equal(t, reply.ID, page.Messages[1].ID)
	require.NoError(t, s.SupportMark(ctx, id, reply.ID, false))
	require.NoError(t, s.SupportMark(ctx, id, 0, true))
	page, e = s.Conversation(ctx, guest, "", 0)
	require.NoError(t, e)
	require.Equal(t, "closed", page.Session.Status)
	_, e = s.SupportSend(ctx, SupportActor{User: 1}, "", in)
	require.NoError(t, e)
	page, e = s.Conversation(ctx, SupportActor{User: 1}, "", 0)
	require.NoError(t, e)
	require.Equal(t, "member@example.test", page.Session.Email)
}

func seedPublicAccounts(t *testing.T, s *Store) {
	t.Helper()
	_, err := s.db.Exec(`INSERT INTO accounts(id,credentials) VALUES (90,'{"api_key":"synthetic","base_url":"https://public.invalid"}');
 INSERT INTO account_groups VALUES(90,1);`)
	require.NoError(t, err)
}

func TestSavedCatalogDraftRequiresOperatorPublication(t *testing.T) {
	s := integrationStore(t)
	seedPublicAccounts(t, s)
	ctx := context.Background()
	_, err := s.db.Exec(`INSERT INTO public_pricing_catalog(model_id, protocol, tools, input_price_cny,
        cache_read_price_cny, output_price_cny, is_public, pricing_version)
        VALUES ('review-model', 'responses', '{}', 2.10, 0.20, 8.50, false, 0);
        INSERT INTO ob_tariff_versions SELECT 'review-route', group_id, tool, protocol, 'review-model', 'CNY',
           '{"input_per_million":1,"cache_read_per_million":0.1,"output_per_million":4}',
           1, 2, retail_bands, '{"verified_account_id":90,"verified_origin":"https://public.invalid"}', now() FROM ob_tariff_versions WHERE version='c1';
        INSERT INTO ob_routes(tariff_version, enabled) VALUES ('review-route', true)`)
	require.NoError(t, err)

	// Exercise both the public read and a bootstrap that was already waiting for the lock.
	public, err := s.PublicCatalog(ctx)
	require.NoError(t, err)
	require.Empty(t, public.Items)
	require.Zero(t, public.Version)
	version, err := s.publishCatalog(ctx, nil, PricePublication{})
	require.NoError(t, err)
	require.Zero(t, version)
	var events int
	require.NoError(t, s.db.QueryRow("SELECT count(*) FROM ob_catalog_publications").Scan(&events))
	require.Zero(t, events)

	in := PricePublication{Changes: []PriceChange{{"review-model", true, "2.10", "0.20", "8.50"}}}
	version, err = s.PublishCatalog(ctx, 1, in)
	require.NoError(t, err)
	require.EqualValues(t, 1, version)
	public, err = s.PublicCatalog(ctx)
	require.NoError(t, err)
	require.Len(t, public.Items, 1)
	require.Equal(t, "2.10", *public.Items[0].Input)
	var operator int64
	require.NoError(t, s.db.QueryRow("SELECT published_by FROM ob_catalog_publications WHERE version=1").Scan(&operator))
	require.EqualValues(t, 1, operator)
}

func TestPortalCatalogPublication(t *testing.T) {
	s := integrationStore(t)
	seedPublicAccounts(t, s)
	db := s.db
	ctx := context.Background()
	_, e := db.Exec(`INSERT INTO groups(id) VALUES(2),(3); INSERT INTO account_groups VALUES (90,2),(90,3);
    INSERT INTO ob_tariff_versions SELECT 'p'||n,CASE n WHEN 4 THEN 1 ELSE n END,CASE n WHEN 4 THEN 'workbuddy' ELSE 'codex_cli' END,'responses','quoted','USD',
        jsonb_build_object('input_per_million',CASE n WHEN 2 THEN 3.005 WHEN 3 THEN 99 ELSE 1.005 END,'cache_read_per_million',0.05,'output_per_million',8),1,1,retail_bands,'{"verified_account_id":90,"verified_origin":"https://public.invalid"}',now()
        FROM ob_tariff_versions CROSS JOIN generate_series(1,4) n WHERE version='c1';
    INSERT INTO ob_routes(tariff_version,enabled) SELECT 'p'||n,n<>3 FROM generate_series(1,4) n`)
	require.NoError(t, e)
	draft, e := s.AdminCatalog(ctx)
	require.NoError(t, e)
	var row AdminPrice
	for _, p := range draft.Items {
		if p.Model == "quoted" {
			row = p
		}
	}
	require.NotNil(t, row.SuggestedInput)
	require.Equal(t, "4.01", *row.SuggestedInput)
	require.Equal(t, "0.10", *row.SuggestedRead)
	require.Equal(t, "16.00", *row.SuggestedOutput)
	before, e := s.PublicCatalog(ctx)
	require.NoError(t, e)
	require.Len(t, before.Items, 1)
	require.EqualValues(t, 1, before.Version)
	var system bool
	require.NoError(t, db.QueryRow("SELECT published_by IS NULL FROM ob_catalog_publications WHERE version=1").Scan(&system))
	require.True(t, system)
	in := PricePublication{Expected: before.Version, Changes: []PriceChange{{"quoted", true, "4.01", "0.10", "16.00"}}}
	v, e := s.PublishCatalog(ctx, 1, in)
	require.NoError(t, e)
	require.EqualValues(t, 2, v)
	_, e = s.PublishCatalog(ctx, 1, in)
	require.Error(t, e)
	first, e := s.PublicCatalog(ctx)
	require.NoError(t, e)
	require.Len(t, first.Items, 1)
	require.Equal(t, "4.01", *first.Items[0].Input)
	encoded, _ := json.Marshal(first)
	for _, internal := range []string{"source_quote", "group_id", "mean", "multiplier", "is_public"} {
		require.NotContains(t, string(encoded), internal)
	}
	// Existing usage keeps its immutable rate even after another publication.
	var old string
	require.NoError(t, db.QueryRow("SELECT tariff_version FROM ob_effective_routes WHERE base_version='p1'").Scan(&old))
	seedFunds(t, s, 1, 20*UnitsPerYuan, 0)
	device := testDevice(t, s, 1, "codex_cli")
	payload := digest("catalog-publication-fixture")
	reserve := func(version string) string {
		id, err := s.Reserve(ctx, Admission{UserID: 1, BindingID: device.ID, RequestID: uuid.NewString(),
			TariffVersion: version, Hold: 6 * UnitsPerYuan, OutputCap: 4096, BodyHash: payload, EvidenceDeadline: time.Now().Add(time.Hour)})
		require.NoError(t, err)
		return id
	}
	alreadyHeld := reserve(old)
	in.Expected = v
	in.Changes[0].Input = "5.20"
	v, e = s.PublishCatalog(ctx, 1, in)
	require.NoError(t, e)
	var actual, historical string
	require.NoError(t, db.QueryRow(`SELECT t.retail_bands->0->>'input_units_per_million' FROM ob_effective_routes r JOIN ob_tariff_versions t ON t.version=r.tariff_version WHERE base_version='p1'`).Scan(&actual))
	require.NoError(t, db.QueryRow("SELECT retail_bands->0->>'input_units_per_million' FROM ob_tariff_versions WHERE version=$1", old).Scan(&historical))
	require.Equal(t, "520000000", actual)
	require.Equal(t, "401000000", historical)
	var fresh string
	require.NoError(t, db.QueryRow("SELECT tariff_version FROM ob_effective_routes WHERE base_version='p1'").Scan(&fresh))
	for _, reservation := range []struct {
		id   string
		want int64
	}{{alreadyHeld, 401000000}, {reserve(fresh), 520000000}} {
		require.NoError(t, s.Dispatch(ctx, reservation.id, payload, 4096))
		var bands []byte
		require.NoError(t, db.QueryRow(`SELECT t.retail_bands FROM ob_reservations r JOIN ob_tariff_versions t ON t.version=r.tariff_version WHERE r.id=$1`, reservation.id).Scan(&bands))
		tariff, err := ParseTariff(bands)
		require.NoError(t, err)
		charged, _, err := tariff.Actual(Tokens{Uncached: 1000000})
		require.NoError(t, err)
		require.Equal(t, reservation.want, charged)
		require.NoError(t, s.Settle(ctx, reservation.id, &Receipt{Reference: "catalog/" + reservation.id, RetailUnits: charged}))
	}
	wallet, err := s.Summary(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, "1079000000", wallet.Available)
	require.Equal(t, "0", wallet.Held)
	in.Expected = v
	in.Changes[0].Public = false
	_, e = s.PublishCatalog(ctx, 1, in)
	require.NoError(t, e)
	after, e := s.PublicCatalog(ctx)
	require.NoError(t, e)
	require.Empty(t, after.Items)
	var active int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM ob_effective_routes WHERE base_version='p1'").Scan(&active))
	require.Zero(t, active)
	require.EqualValues(t, v+1, after.Version)
}
