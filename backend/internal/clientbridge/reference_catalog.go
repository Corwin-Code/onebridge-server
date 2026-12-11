package clientbridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"

	"github.com/lib/pq"
)

// ReferencePrice contains only the retail fields reviewed for announcement.
type ReferencePrice struct {
	Model  string `json:"model_id"`
	Input  string `json:"input_price_cny"`
	Read   string `json:"cache_read_price_cny"`
	Output string `json:"output_price_cny"`
}

type ReferenceEdition struct {
	Version int64            `json:"reference_version"`
	Items   []ReferencePrice `json:"items"`
}

type ReferencePublication struct {
	Expected int64            `json:"expected_version"`
	Items    []ReferencePrice `json:"items"`
}

type WebsitePrices struct {
	Catalog[Price]
	Reference ReferenceEdition `json:"reference_prices"`
}

const latestReferenceSQL = `SELECT version, items FROM ob_reference_price_publications ORDER BY version DESC LIMIT 1`

func (s *Store) ReferenceEdition(ctx context.Context) (ReferenceEdition, error) {
	return scanReferenceEdition(s.db.QueryRowContext(ctx, latestReferenceSQL))
}

func scanReferenceEdition(row *sql.Row) (ReferenceEdition, error) {
	edition := ReferenceEdition{Items: []ReferencePrice{}}
	var raw []byte
	err := row.Scan(&edition.Version, &raw)
	if err == sql.ErrNoRows {
		return edition, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &edition.Items)
	}
	return edition, err
}

// WebsiteCatalog reads the live and announced prices in the same PostgreSQL snapshot.
func (s *Store) WebsiteCatalog(ctx context.Context) (WebsitePrices, error) {
	var page WebsitePrices
	if err := s.EnsureInitialCatalog(ctx); err != nil {
		return page, err
	}
	var live, announced []byte
	err := s.db.QueryRowContext(ctx, `SELECT live.version, live.items, coalesce(ref.version,0),
		coalesce(ref.items,'[]'::jsonb)
		FROM (`+publicCatalogSQL+`) live(version,items)
		LEFT JOIN (`+latestReferenceSQL+`) ref ON true`).
		Scan(&page.Version, &live, &page.Reference.Version, &announced)
	if err != nil {
		return page, err
	}
	if err = json.Unmarshal(live, &page.Items); err != nil {
		return page, err
	}
	if err = json.Unmarshal(announced, &page.Reference.Items); err != nil {
		return page, err
	}
	active := make(map[string]bool, len(page.Items))
	for _, p := range page.Items {
		active[p.Model] = true
	}
	page.Reference.Items = slices.DeleteFunc(page.Reference.Items, func(p ReferencePrice) bool { return active[p.Model] })
	return page, nil
}

// PublishReferencePrices replaces the announced list. An empty list withdraws it.
// It never writes routes, callable catalog flags or billing tariffs.
func (s *Store) PublishReferencePrices(ctx context.Context, user int64, in ReferencePublication) (int64, error) {
	if in.Expected < 0 || in.Items == nil || len(in.Items) > 500 {
		return 0, fault(400, "invalid_reference_publication")
	}
	items := slices.Clone(in.Items)
	slices.SortFunc(items, func(a, b ReferencePrice) int { return strings.Compare(a.Model, b.Model) })
	ids := make([]string, len(items))
	for i, p := range items {
		if p.Model == "" || (i > 0 && p.Model == ids[i-1]) || !retailDecimal.MatchString(p.Input) ||
			!retailDecimal.MatchString(p.Read) || !retailDecimal.MatchString(p.Output) {
			return 0, fault(422, "invalid_reference_price")
		}
		ids[i] = p.Model
	}
	var version int64
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		// The same lock serializes draft imports and live publications.
		if _, e := tx.ExecContext(ctx, "SELECT version FROM ob_catalog_revision FOR UPDATE"); e != nil {
			return e
		}
		last, e := scanReferenceEdition(tx.QueryRowContext(ctx, latestReferenceSQL))
		if e != nil {
			return e
		}
		version = last.Version
		if slices.Equal(items, last.Items) && (in.Expected == version || in.Expected == version-1) {
			return nil
		}
		if in.Expected != version {
			return fault(409, "reference_version_changed")
		}
		// Compare with saved standard retail prices, including zero. Unsaved edits
		// and stale drafts must never silently become a public quote.
		rows, e := tx.QueryContext(ctx, `SELECT model_id, input_price_cny::text, cache_read_price_cny::text,
			output_price_cny::text FROM public_pricing_catalog WHERE NOT is_public
			AND model_id = ANY($1)`, pq.Array(ids))
		if e != nil {
			return e
		}
		defer func() { _ = rows.Close() }()
		saved := make(map[string]ReferencePrice, len(items))
		for rows.Next() {
			var p ReferencePrice
			if e = rows.Scan(&p.Model, &p.Input, &p.Read, &p.Output); e != nil {
				return e
			}
			saved[p.Model] = p
		}
		if e = rows.Err(); e != nil {
			return e
		}
		for _, p := range items {
			if saved[p.Model] != p {
				return fault(409, "reference_draft_changed")
			}
		}
		raw, e := json.Marshal(items)
		if e != nil {
			return e
		}
		version++
		_, e = tx.ExecContext(ctx, `INSERT INTO ob_reference_price_publications(version,published_by,items) VALUES($1,$2,$3)`, version, user, raw)
		return e
	})
	return version, err
}
