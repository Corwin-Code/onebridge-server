package clientbridge

import (
	"context"
	"encoding/json"
	"regexp"
)

type Price struct {
	Name     string   `json:"display_name"`
	Family   string   `json:"family"`
	Sort     int      `json:"sort_order"`
	Write    string   `json:"cache_write_price_cny"`
	Model    string   `json:"model_id"`
	Protocol string   `json:"protocol"`
	Tools    []string `json:"tools"`
	Input    *string  `json:"input_price_cny"`
	Read     *string  `json:"cache_read_price_cny"`
	Output   *string  `json:"output_price_cny"`
	// The rest is set for a model billed on the native path, whose prices the
	// billing engine works out. The four prices above are then those of the
	// first band outside the listed hours, and Write is the price of the
	// shortest cache lifetime.
	Writes map[string]string `json:"cache_write_price_cny_by_ttl,omitempty"`
	Bands  []PriceBand       `json:"price_bands,omitempty"`
	Hours  *PriceHours       `json:"time_prices,omitempty"`
}

// PriceBand is the price of a request whose whole input, cache reads and
// writes included, is no longer than Limit. The whole request is charged at
// the prices of its band. Bands are listed only when there is more than one.
type PriceBand struct {
	Limit  *int64            `json:"max_context_tokens_inclusive"`
	Input  string            `json:"input_price_cny"`
	Read   string            `json:"cache_read_price_cny"`
	Output string            `json:"output_price_cny"`
	Writes map[string]string `json:"cache_write_price_cny_by_ttl"`
}

// PriceHours lists the hours of the day, in Timezone, in which a request costs
// Factor times its listed price.
type PriceHours struct {
	Timezone string        `json:"timezone"`
	Weekdays bool          `json:"weekdays_only"`
	Periods  []PricePeriod `json:"periods"`
}
type PricePeriod struct {
	Start  string `json:"start"`
	End    string `json:"end"`
	Factor string `json:"price_factor"`
}

// NativeRoutes maps each model the native path serves to user to the group it
// is served from: an exclusive group the account was granted, where one is
// listed for the model, and the retail group otherwise. User zero is nobody in
// particular and gets the retail groups, which is what the public catalog
// states.
//
// A route to a group that admission would turn down is left out, so a reader
// sees the routes a request can take, and the group is the one admission picks.
func (s *Store) NativeRoutes(ctx context.Context, user int64) (map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT ON (r.model_id) r.model_id,r.group_id FROM (`+nativeGroups+`) r JOIN groups g ON g.id=r.group_id
 WHERE `+nativeGroupUsable+` ORDER BY r.model_id,r.own DESC,r.group_id`, user)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int64{}
	for rows.Next() {
		var model string
		var group int64
		if err = rows.Scan(&model, &group); err != nil {
			return nil, err
		}
		out[model] = group
	}
	return out, rows.Err()
}

type Catalog[T any] struct {
	Version int64 `json:"pricing_version"`
	Items   []T   `json:"items"`
}

// listedSQL holds for a catalog row p that has a retail group in use. A
// published row is offered to its tools once it has one. Whether that group
// states a price for the model is the billing engine's to say: the handler
// asks it, and leaves out a model it cannot price.
const listedSQL = `EXISTS (SELECT FROM (SELECT model_id,group_id,false AS own FROM ob_native_routes) r JOIN groups g ON g.id=r.group_id
   WHERE r.model_id=p.model_id AND ` + nativeGroupUsable + `)`

// The prices read here are those the operator recorded with the model. The
// handler replaces them with what the billing engine charges.
const publicCatalogSQL = `SELECT version,COALESCE((SELECT jsonb_agg(jsonb_build_object(
      'model_id',p.model_id,'display_name',coalesce(nullif(p.display_name,''),p.model_id),
      'family',p.family,'sort_order',p.sort_order,'cache_write_price_cny',p.cache_write_price_cny::text,
      'protocol',p.protocol,'tools',p.tools,'input_price_cny',p.input_price_cny::text,
      'cache_read_price_cny',p.cache_read_price_cny::text,'output_price_cny',p.output_price_cny::text) ORDER BY p.sort_order,p.model_id)
      FROM public_pricing_catalog p WHERE p.status='published' AND ` + listedSQL + `),'[]') FROM ob_catalog_revision`

// PublicCatalog lists the published models that have a retail group in use.
func (s *Store) PublicCatalog(ctx context.Context) (Catalog[Price], error) {
	result := Catalog[Price]{Items: []Price{}}
	var raw []byte
	err := s.db.QueryRowContext(ctx, publicCatalogSQL).Scan(&result.Version, &raw)
	if err == nil {
		err = json.Unmarshal(raw, &result.Items)
	}
	return result, err
}

var retailDecimal = regexp.MustCompile(`^(0|[1-9][0-9]{0,9})(\.[0-9]{1,2})?$`)
