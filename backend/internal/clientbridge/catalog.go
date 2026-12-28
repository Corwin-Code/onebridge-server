package clientbridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"

	"github.com/google/uuid"
	"github.com/lib/pq"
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

type AdminPrice struct {
	Price
	Public          bool    `json:"is_public"`
	Available       bool    `json:"can_publish"`
	Mean            *string `json:"mean_input_cny,omitempty"`
	SuggestedInput  *string `json:"suggested_input,omitempty"`
	SuggestedRead   *string `json:"suggested_cache_read,omitempty"`
	SuggestedOutput *string `json:"suggested_output,omitempty"`
}
type PriceChange struct {
	Model  string `json:"model_id"`
	Public bool   `json:"is_public"`
	Input  string `json:"input_price_cny"`
	Read   string `json:"cache_read_price_cny"`
	Output string `json:"output_price_cny"`
}
type PricePublication struct {
	Expected int64         `json:"expected_version"`
	Changes  []PriceChange `json:"changes"`
}
type Catalog[T any] struct {
	Version int64 `json:"pricing_version"`
	Items   []T   `json:"items"`
}

const callablePriceSQL = `EXISTS (SELECT FROM ob_public_catalog_routes r
   JOIN ob_catalog_tariffs b ON b.base_version=r.tariff_version AND b.pricing_version=p.pricing_version
   WHERE r.model=p.model_id)`

const publicCatalogSQL = `SELECT version,COALESCE((SELECT jsonb_agg(jsonb_build_object(
      'model_id',p.model_id,'display_name',coalesce(nullif(p.display_name,''),p.model_id),
      'family',p.family,'sort_order',p.sort_order,'cache_write_price_cny',p.cache_write_price_cny::text,
      'protocol',p.protocol,'tools',ARRAY(SELECT DISTINCT r.tool FROM ob_public_catalog_routes r JOIN ob_catalog_tariffs b ON b.base_version=r.tariff_version
        WHERE r.model=p.model_id AND b.pricing_version=p.pricing_version ORDER BY r.tool),'input_price_cny',p.input_price_cny::text,
      'cache_read_price_cny',p.cache_read_price_cny::text,'output_price_cny',p.output_price_cny::text) ORDER BY p.sort_order,p.model_id)
      FROM public_pricing_catalog p WHERE p.status='published' AND ` + callablePriceSQL + `),'[]') FROM ob_catalog_revision`

func (s *Store) PublicCatalog(ctx context.Context) (Catalog[Price], error) {
	result := Catalog[Price]{Items: []Price{}}
	var raw []byte
	err := s.db.QueryRowContext(ctx, publicCatalogSQL).Scan(&result.Version, &raw)
	if err == nil {
		err = json.Unmarshal(raw, &result.Items)
	}
	return result, err
}

const adminPricesSQL = `WITH candidates(model_id) AS (
    SELECT model FROM ob_tariff_versions WHERE NOT (rules ? 'catalog_version') AND NOT (rules ? 'pilot_binding')
    UNION SELECT model_id FROM public_pricing_catalog
    UNION SELECT m FROM groups g CROSS JOIN LATERAL jsonb_array_elements_text(
        CASE WHEN jsonb_typeof(g.model_allowlist->'models')='array' THEN g.model_allowlist->'models' ELSE '[]'::jsonb END) m
        WHERE g.deleted_at IS NULL AND m ~ '^[A-Za-z0-9][A-Za-z0-9._:/-]{0,199}$'
), meta AS (
    SELECT model AS id,string_agg(DISTINCT protocol,' / ' ORDER BY protocol) AS protocol,
        array_agg(DISTINCT tool ORDER BY tool) AS tools,true AS can_publish
    FROM ob_public_catalog_routes GROUP BY model
), cost AS (
    SELECT model,CASE WHEN count(input_cost)=count(*) THEN avg(input_cost) END AS i,
      CASE WHEN count(cache_cost)=count(*) THEN avg(cache_cost) END AS c,
      CASE WHEN count(output_cost)=count(*) THEN avg(output_cost) END AS o FROM ob_catalog_route_costs q WHERE EXISTS (SELECT FROM ob_public_catalog_routes r WHERE (r.model,r.group_id)=(q.model,q.group_id)) GROUP BY model
)
SELECT m.model_id,coalesce(meta.protocol,p.protocol,''),coalesce(meta.tools,p.tools,ARRAY[]::text[]),
 p.input_price_cny::text,p.cache_read_price_cny::text,p.output_price_cny::text,coalesce(p.is_public,false),
 coalesce(meta.can_publish,false),round(cost.i,6)::text,round(cost.i*2,2)::text,round(cost.c*2,2)::text,round(cost.o*2,2)::text
 FROM candidates m LEFT JOIN meta ON meta.id=m.model_id LEFT JOIN cost ON cost.model=m.model_id
 LEFT JOIN public_pricing_catalog p USING(model_id) WHERE p.deleted_at IS NULL ORDER BY m.model_id`

func readCatalogDraft(ctx context.Context, tx *sql.Tx) (Catalog[AdminPrice], error) {
	out := Catalog[AdminPrice]{Items: []AdminPrice{}}
	if e := tx.QueryRowContext(ctx, "SELECT version FROM ob_catalog_revision").Scan(&out.Version); e != nil {
		return out, e
	}
	rows, e := tx.QueryContext(ctx, adminPricesSQL)
	if e != nil {
		return out, e
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var p AdminPrice
		if err := rows.Scan(&p.Model, &p.Protocol, pq.Array(&p.Tools), &p.Input, &p.Read, &p.Output, &p.Public, &p.Available, &p.Mean, &p.SuggestedInput, &p.SuggestedRead, &p.SuggestedOutput); err != nil {
			return out, err
		}
		out.Items = append(out.Items, p)
	}
	return out, rows.Err()
}
func (s *Store) AdminCatalog(ctx context.Context) (Catalog[AdminPrice], error) {
	tx, e := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if e != nil {
		return Catalog[AdminPrice]{}, e
	}
	defer func() { _ = tx.Rollback() }()
	return readCatalogDraft(ctx, tx)
}

var retailDecimal = regexp.MustCompile(`^(0|[1-9][0-9]{0,9})(\.[0-9]{1,2})?$`)

func (s *Store) PublishCatalog(ctx context.Context, user int64, in PricePublication) (int64, error) {
	var next int64
	if user <= 0 || len(in.Changes) == 0 || len(in.Changes) > 500 {
		return 0, fault(400, "invalid_price_changes")
	}
	e := s.transaction(ctx, func(tx *sql.Tx) error {
		if e := tx.QueryRowContext(ctx, "SELECT version+1 FROM ob_catalog_revision FOR UPDATE").Scan(&next); e != nil {
			return e
		}
		if in.Expected != next-1 {
			return fault(409, "price_version_changed")
		}
		draft, e := readCatalogDraft(ctx, tx)
		if e != nil {
			return e
		}
		known := map[string]AdminPrice{}
		for _, p := range draft.Items {
			known[p.Model] = p
		}
		if len(in.Changes) == 0 {
			next--
			return nil
		}
		raw, e := json.Marshal(in.Changes)
		if e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO ob_catalog_publications(version,published_by,entries) VALUES ($1,$2,$3)", next, user, raw); e != nil {
			return e
		}
		for _, p := range in.Changes {
			// Older consoles cannot replace a managed mapping or publish its draft.
			var protected bool
			if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM public_pricing_catalog WHERE model_id=$1 AND
              (draft IS NOT NULL OR deleted_at IS NOT NULL OR display_name<>''))`, p.Model).Scan(&protected); e != nil {
				return e
			}
			if protected {
				return fault(409, "use_model_editor")
			}
			current, ok := known[p.Model]
			delete(known, p.Model)
			if !ok || !retailDecimal.MatchString(p.Input) || !retailDecimal.MatchString(p.Read) || !retailDecimal.MatchString(p.Output) {
				return fault(422, "invalid_model_price")
			}
			_, e = tx.ExecContext(ctx, `INSERT INTO public_pricing_catalog(model_id,protocol,tools,input_price_cny,cache_read_price_cny,output_price_cny,is_public,pricing_version) VALUES($1,$2,$3,$4,$5,$6,$7,$8)
              ON CONFLICT(model_id) DO UPDATE SET protocol=excluded.protocol,tools=excluded.tools,input_price_cny=excluded.input_price_cny,cache_read_price_cny=excluded.cache_read_price_cny,output_price_cny=excluded.output_price_cny,is_public=excluded.is_public,pricing_version=excluded.pricing_version,updated_at=now()`, p.Model, current.Protocol, pq.Array(current.Tools), p.Input, p.Read, p.Output, p.Public, next)
			if e != nil {
				return e
			}
			// Publishing a display price never enables an inactive model.
			if !current.Available || !p.Public {
				continue
			}
			// Every base route retains its own limits, cache-write terms and switching policy.
			_, e = tx.ExecContext(ctx, `WITH picked AS MATERIALIZED (
              SELECT t.*, $1::text||'/'||row_number() OVER(ORDER BY t.version) AS fresh
              FROM ob_public_catalog_routes r JOIN ob_tariff_versions t ON t.version=r.tariff_version WHERE t.model=$2 AND NOT (t.rules ? 'catalog_version')
            ), snapshots AS (
              INSERT INTO ob_tariff_versions(version,group_id,tool,protocol,model,purchase_unit,source_quote,exchange_rate,multiplier,retail_bands,rules,effective_at)
              SELECT fresh,group_id,tool,protocol,model,purchase_unit,source_quote,exchange_rate,multiplier,
                (SELECT jsonb_agg(b || jsonb_build_object('input_units_per_million',round($3::numeric*100000000)::text,
                   'cache_read_units_per_million',round($4::numeric*100000000)::text,'output_units_per_million',round($5::numeric*100000000)::text) ORDER BY n)
                 FROM jsonb_array_elements(retail_bands) WITH ORDINALITY AS el(b,n)),rules,effective_at FROM picked RETURNING version
            ) INSERT INTO ob_catalog_tariffs(base_version,pricing_version,tariff_version)
              SELECT t.version,$6,n.version FROM picked t JOIN snapshots n ON n.version=t.fresh`, uuid.NewString(), p.Model, p.Input, p.Read, p.Output, next)
			if e != nil {
				return e
			}
		}
		_, e = tx.ExecContext(ctx, "UPDATE ob_catalog_revision SET version=$1", next)
		return e
	})
	if e == nil {
		s.invalidateCatalog(ctx, next)
	}
	return next, e
}
