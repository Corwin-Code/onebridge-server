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
	Model    string   `json:"model_id"`
	Protocol string   `json:"protocol"`
	Tools    []string `json:"tools"`
	Input    *string  `json:"input_price_cny"`
	Read     *string  `json:"cache_read_price_cny"`
	Output   *string  `json:"output_price_cny"`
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
      'model_id',p.model_id,'protocol',p.protocol,'tools',p.tools,'input_price_cny',p.input_price_cny::text,
      'cache_read_price_cny',p.cache_read_price_cny::text,'output_price_cny',p.output_price_cny::text) ORDER BY p.model_id)
      FROM public_pricing_catalog p WHERE p.is_public AND ` + callablePriceSQL + `),'[]') FROM ob_catalog_revision`

func (s *Store) PublicCatalog(ctx context.Context) (Catalog[Price], error) {
	result := Catalog[Price]{Items: []Price{}}
	var raw []byte
	if err := s.EnsureInitialCatalog(ctx); err != nil {
		return result, err
	}
	err := s.db.QueryRowContext(ctx, publicCatalogSQL).Scan(&result.Version, &raw)
	if err == nil {
		err = json.Unmarshal(raw, &result.Items)
	}
	return result, err
}

// EnsureInitialCatalog seeds an empty catalogue. A saved draft reserves its first publication for the operator.
func (s *Store) EnsureInitialCatalog(ctx context.Context) error {
	var bootstrap bool
	err := s.db.QueryRowContext(ctx, `SELECT version=0 AND NOT EXISTS(SELECT FROM public_pricing_catalog)
        AND EXISTS(SELECT FROM ob_public_catalog_routes) FROM ob_catalog_revision`).Scan(&bootstrap)
	if err != nil {
		return err
	}
	if bootstrap {
		if _, err = s.publishCatalog(ctx, nil, PricePublication{}); err != nil {
			return err
		}
	}
	return nil
}

const adminPricesSQL = `WITH candidates(model_id) AS (
    SELECT model FROM ob_tariff_versions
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
 LEFT JOIN public_pricing_catalog p USING(model_id) ORDER BY m.model_id`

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
	return s.publishCatalog(ctx, &user, in)
}
func (s *Store) publishCatalog(ctx context.Context, user *int64, in PricePublication) (int64, error) {
	var next int64
	if user != nil && (len(in.Changes) == 0 || len(in.Changes) > 500) {
		return 0, fault(400, "invalid_price_changes")
	}
	e := s.transaction(ctx, func(tx *sql.Tx) error {
		if e := tx.QueryRowContext(ctx, "SELECT version+1 FROM ob_catalog_revision FOR UPDATE").Scan(&next); e != nil {
			return e
		}
		if user == nil {
			if next != 1 {
				next--
				return nil
			}
			// A draft import can commit between the initial check and the revision lock.
			var hasDraft bool
			if e := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM public_pricing_catalog)").Scan(&hasDraft); e != nil {
				return e
			}
			if hasDraft {
				next--
				return nil
			}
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
			if user == nil && p.Available && p.SuggestedInput != nil && p.SuggestedRead != nil && p.SuggestedOutput != nil {
				in.Changes = append(in.Changes, PriceChange{p.Model, true, *p.SuggestedInput, *p.SuggestedRead, *p.SuggestedOutput})
			}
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
              FROM ob_public_catalog_routes r JOIN ob_tariff_versions t ON t.version=r.tariff_version WHERE t.model=$2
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
	return next, e
}
