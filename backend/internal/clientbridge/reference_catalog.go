package clientbridge

import (
	"context"
	"encoding/json"
)

// WebsitePrices is a compatibility projection for deployed clients. Both sets
// come from one catalogue and one revision. Only bound routes are callable.
type WebsitePrices struct {
	Catalog[Price]
	Reference struct {
		Version int64 `json:"reference_version"`
		Items   []struct {
			Model  string `json:"model_id"`
			Input  string `json:"input_price_cny"`
			Read   string `json:"cache_read_price_cny"`
			Output string `json:"output_price_cny"`
		} `json:"items"`
	} `json:"reference_prices"`
}

func (s *Store) WebsiteCatalog(ctx context.Context) (WebsitePrices, error) {
	var page WebsitePrices
	if err := s.EnsureInitialCatalog(ctx); err != nil {
		return page, err
	}
	var live, paused []byte
	err := s.db.QueryRowContext(ctx, `SELECT live.version,live.items,COALESCE((
      SELECT jsonb_agg(jsonb_build_object('model_id',p.model_id,'input_price_cny',p.input_price_cny::text,
        'cache_read_price_cny',p.cache_read_price_cny::text,'output_price_cny',p.output_price_cny::text) ORDER BY p.model_id)
        FROM public_pricing_catalog p WHERE p.is_public AND NOT (`+callablePriceSQL+`)), '[]')
        FROM (`+publicCatalogSQL+`) live(version,items)`).Scan(&page.Version, &live, &paused)
	if err != nil {
		return page, err
	}
	page.Reference.Version = page.Version
	if err = json.Unmarshal(live, &page.Items); err != nil {
		return page, err
	}
	err = json.Unmarshal(paused, &page.Reference.Items)
	return page, err
}
