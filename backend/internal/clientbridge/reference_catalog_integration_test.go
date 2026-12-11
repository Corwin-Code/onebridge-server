//go:build integration

package clientbridge

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReferencePricePublicationIsIndependentOfBilling(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	_, err := s.db.Exec(`INSERT INTO public_pricing_catalog(model_id,protocol,tools,input_price_cny,
		cache_read_price_cny,output_price_cny,is_public,pricing_version)
		VALUES ('review-model','responses','{}',2.10,0,8.50,false,0)`)
	require.NoError(t, err)
	p := ReferencePrice{Model: "review-model", Input: "2.10", Read: "0.00", Output: "8.50"}
	var routesBefore, tariffsBefore int
	require.NoError(t, s.db.QueryRow("SELECT (SELECT count(*) FROM ob_effective_routes), count(*) FROM ob_tariff_versions").Scan(&routesBefore, &tariffsBefore))
	req := ReferencePublication{Items: []ReferencePrice{p}}
	v, err := s.PublishReferencePrices(ctx, 1, req)
	require.NoError(t, err)
	require.EqualValues(t, 1, v)
	replay, err := s.PublishReferencePrices(ctx, 1, req)
	require.NoError(t, err)
	require.Equal(t, v, replay)

	page, err := s.WebsiteCatalog(ctx)
	require.NoError(t, err)
	require.Empty(t, page.Items)
	require.Zero(t, page.Version)
	require.Equal(t, []ReferencePrice{p}, page.Reference.Items)
	live, err := s.PublicCatalog(ctx)
	require.NoError(t, err)
	require.Empty(t, live.Items)
	var effective, liveEvents, editions, operator int
	require.NoError(t, s.db.QueryRow(`SELECT (SELECT count(*) FROM ob_catalog_tariffs),
		(SELECT count(*) FROM ob_catalog_publications),count(*),max(published_by)
		FROM ob_reference_price_publications`).Scan(&effective, &liveEvents, &editions, &operator))
	require.Equal(t, []int{0, 0, 1, 1}, []int{effective, liveEvents, editions, operator})
	var routesAfter, tariffsAfter int
	require.NoError(t, s.db.QueryRow("SELECT (SELECT count(*) FROM ob_effective_routes), count(*) FROM ob_tariff_versions").Scan(&routesAfter, &tariffsAfter))
	require.Equal(t, []int{routesBefore, tariffsBefore}, []int{routesAfter, tariffsAfter})

	// Editing a hidden draft cannot change a published snapshot.
	_, err = s.db.Exec(`UPDATE public_pricing_catalog SET output_price_cny=9 WHERE model_id='review-model'`)
	require.NoError(t, err)
	page, err = s.WebsiteCatalog(ctx)
	require.NoError(t, err)
	require.Equal(t, p.Output, page.Reference.Items[0].Output)
	changed := p
	changed.Output = "9.00"
	_, err = s.PublishReferencePrices(ctx, 1, ReferencePublication{0, []ReferencePrice{changed}})
	wantFault(t, err, "reference_version_changed")
	stale := p
	stale.Read = "2.00"
	_, err = s.PublishReferencePrices(ctx, 1, ReferencePublication{1, []ReferencePrice{stale}})
	wantFault(t, err, "reference_draft_changed")
	_, err = s.PublishReferencePrices(ctx, 1, ReferencePublication{1, []ReferencePrice{p, p}})
	wantFault(t, err, "invalid_reference_price")

	// A later callable publication supersedes its preview without duplicating the model.
	_, err = s.db.Exec(`INSERT INTO ob_tariff_versions SELECT 'ref-route', group_id, tool, protocol, 'review-model', 'CNY',
		'{"input_per_million":1,"cache_read_per_million":0.1,"output_per_million":4}',
		1, 2, retail_bands, rules, now() FROM ob_tariff_versions WHERE version='c1';
		INSERT INTO ob_routes(tariff_version,enabled) VALUES ('ref-route',true)`)
	require.NoError(t, err)
	_, err = s.PublishCatalog(ctx, 1, PricePublication{Changes: []PriceChange{{p.Model, true, "2.10", "0.00", "9.00"}}})
	require.NoError(t, err)
	page, err = s.WebsiteCatalog(ctx)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Empty(t, page.Reference.Items)
	require.Equal(t, "9.00", *page.Items[0].Output)
	v, err = s.PublishReferencePrices(ctx, 1, ReferencePublication{1, []ReferencePrice{}})
	require.NoError(t, err)
	require.EqualValues(t, 2, v)
	edition, err := s.ReferenceEdition(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 2, edition.Version)
	require.Empty(t, edition.Items)
}

func TestConcurrentReferencePublications(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	_, err := s.db.Exec(`INSERT INTO public_pricing_catalog(model_id,protocol,tools,input_price_cny,
		cache_read_price_cny,output_price_cny,is_public,pricing_version)
		SELECT model,'responses','{}',1,0,2,false,0 FROM unnest(ARRAY['example-a','example-b']) model`)
	require.NoError(t, err)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, model := range []string{"example-a", "example-b"} {
		go func() {
			<-start
			_, e := s.PublishReferencePrices(ctx, 1, ReferencePublication{0, []ReferencePrice{{model, "1.00", "0.00", "2.00"}}})
			results <- e
		}()
	}
	close(start)
	success := 0
	for range 2 {
		if e := <-results; e == nil {
			success++
		} else {
			wantFault(t, e, "reference_version_changed")
		}
	}
	require.Equal(t, 1, success)
	edition, err := s.ReferenceEdition(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, edition.Version)
	require.Len(t, edition.Items, 1)
}
