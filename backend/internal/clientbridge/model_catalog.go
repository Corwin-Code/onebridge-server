package clientbridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// Model is the operator representation. No field from ModelRoute is serialized
// by the public endpoints, including on errors.
type Model struct {
	ID     string       `json:"model_id"`
	Name   string       `json:"display_name"`
	Family string       `json:"family"`
	Tools  []string     `json:"tools"`
	Input  string       `json:"input_price_cny"`
	Read   string       `json:"cache_read_price_cny"`
	Output string       `json:"output_price_cny"`
	Write  string       `json:"cache_write_price_cny"`
	Sort   int          `json:"sort_order"`
	Status string       `json:"status"`
	Routes []ModelRoute `json:"routes"`
}
type ModelRoute struct {
	Group    int64     `json:"group_id"`
	Upstream string    `json:"upstream_model"`
	Priority int       `json:"priority"`
	Enabled  bool      `json:"enabled"`
	Cost     ModelCost `json:"cost_cny"`
}
type ModelCost struct {
	Input  string `json:"input_per_million,omitempty"`
	Read   string `json:"cache_read_per_million,omitempty"`
	Output string `json:"output_per_million,omitempty"`
	Write  string `json:"cache_write_per_million,omitempty"`
}
type ModelList struct {
	Version   int64    `json:"catalog_version"`
	Published int      `json:"published_count"`
	Pending   []string `json:"pending_model_ids"`
	Live      []string `json:"published_model_ids"`
	Items     []Model  `json:"items"`
}
type ModelEdit struct {
	Expected int64 `json:"expected_version"`
	Model
}
type ModelPublish struct {
	Expected int64    `json:"expected_version"`
	IDs      []string `json:"model_ids"`
}

func (m *Model) validate() error {
	if m.Routes == nil {
		m.Routes = []ModelRoute{}
	}
	if !routeModel.MatchString(m.ID) || strings.Contains(m.ID, "/") || strings.TrimSpace(m.Name) == "" || len(m.Name) > 160 ||
		strings.TrimSpace(m.Family) == "" || len(m.Family) > 80 || (m.Status != "draft" && m.Status != "published") ||
		len(m.Tools) == 0 || len(m.Routes) > 64 || m.Sort < 0 || m.Sort > 1_000_000 {
		return fault(422, "invalid_model")
	}
	for i, t := range m.Tools {
		if !slices.Contains([]string{"codex_cli", "workbuddy", "claude_code"}, t) || slices.Contains(m.Tools[:i], t) {
			return fault(422, "invalid_tool")
		}
	}
	// Every price is stated, the cache write price included. A price left out
	// would otherwise be saved as zero, and usage metered at it would be free.
	for _, p := range []string{m.Input, m.Read, m.Output, m.Write} {
		if !retailDecimal.MatchString(p) {
			return fault(422, "invalid_model_price")
		}
	}
	if !positiveQuote(m.Input) || !positiveQuote(m.Output) {
		return fault(422, "invalid_model_price")
	}
	groups, priorities := map[int64]bool{}, map[int]bool{}
	for _, r := range m.Routes {
		if r.Group <= 0 || groups[r.Group] || r.Priority < 1 || r.Priority > 10000 || priorities[r.Priority] || !routeModel.MatchString(r.Upstream) {
			return fault(422, "invalid_model_route")
		}
		for _, p := range []string{r.Cost.Input, r.Cost.Read, r.Cost.Output, r.Cost.Write} {
			if p != "" && !quoteDecimal.MatchString(p) {
				return fault(422, "invalid_cost")
			}
		}
		groups[r.Group], priorities[r.Priority] = true, true
	}
	slices.SortFunc(m.Routes, func(a, b ModelRoute) int { return a.Priority - b.Priority })
	if m.Status == "published" && (len(m.Routes) == 0 || m.Routes[0].Priority != 1) {
		return fault(422, "primary_required")
	}
	if m.Status == "published" && !slices.ContainsFunc(m.Routes, func(r ModelRoute) bool { return r.Enabled }) {
		return fault(422, "enabled_route_required")
	}
	return nil
}

const readModelRows = `SELECT coalesce(p.draft,jsonb_build_object(
 'model_id',p.model_id,'display_name',coalesce(nullif(p.display_name,''),p.model_id),'family',p.family,'tools',p.tools,
 'input_price_cny',p.input_price_cny::text,'cache_read_price_cny',p.cache_read_price_cny::text,
 'output_price_cny',p.output_price_cny::text,'cache_write_price_cny',p.cache_write_price_cny::text,
 'sort_order',p.sort_order,'status',p.status,'routes',coalesce((
 SELECT jsonb_agg(jsonb_build_object('group_id',r.group_id,'priority',r.priority,'enabled',r.enabled,
 'upstream_model',r.upstream_model,'cost_cny',r.source_quote) ORDER BY r.priority)
 FROM ob_model_routes r WHERE r.model_id=p.model_id AND r.pricing_version=p.pricing_version),'[]')))
 FROM public_pricing_catalog p WHERE p.deleted_at IS NULL`

func (s *Store) Models(ctx context.Context) (out ModelList, err error) {
	out.Items = []Model{}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback() }()
	// Drafts may shadow live prices and visibility. Return both sets in the same
	// snapshot as the editable rows so a reload never loses pending changes.
	if err = tx.QueryRowContext(ctx, `SELECT version,
   ARRAY(SELECT model_id FROM public_pricing_catalog WHERE deleted_at IS NULL AND draft IS NOT NULL ORDER BY model_id),
   ARRAY(SELECT model_id FROM public_pricing_catalog p WHERE p.status='published' AND `+callablePriceSQL+` ORDER BY model_id)
   FROM ob_catalog_revision`).Scan(&out.Version, pq.Array(&out.Pending), pq.Array(&out.Live)); err != nil {
		return out, err
	}
	out.Published = len(out.Live)
	rows, err := tx.QueryContext(ctx, readModelRows+" ORDER BY p.sort_order,p.model_id")
	if err != nil {
		return out, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var m Model
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return out, err
		}
		if err = json.Unmarshal(raw, &m); err != nil {
			return out, err
		}
		out.Items = append(out.Items, m)
	}
	return out, rows.Err()
}
func (s *Store) Model(ctx context.Context, id string) (Model, error) {
	var m Model
	var raw []byte
	if err := s.db.QueryRowContext(ctx, readModelRows+" AND p.model_id=$1", id).Scan(&raw); err != nil {
		return m, queryError(err)
	}
	err := json.Unmarshal(raw, &m)
	return m, err
}

func (s *Store) RouteOptions(ctx context.Context) (json.RawMessage, error) {
	var b []byte
	e := s.db.QueryRowContext(ctx, `SELECT coalesce(jsonb_agg(q ORDER BY group_id),'[]') FROM (
 SELECT group_id,platform,count(*) AS accounts FROM ob_route_accounts
 WHERE schedulable AND NOT private_only AND NOT is_exclusive AND platform IN ('openai','anthropic')
 GROUP BY group_id,platform) q`).Scan(&b)
	return b, e
}
func lockRevision(ctx context.Context, tx *sql.Tx, expected int64) error {
	var v int64
	if err := tx.QueryRowContext(ctx, "SELECT version FROM ob_catalog_revision FOR UPDATE").Scan(&v); err != nil {
		return err
	}
	if expected != v {
		return fault(409, "price_version_changed")
	}
	return nil
}

// All edits stay out of the live projection until a versioned publish.
// Withdrawal and deletion are immediate, serialized against publishers.
func (s *Store) EditModel(ctx context.Context, operator int64, action, id string, in ModelEdit) (int64, error) {
	v := in.Expected
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		if err := lockRevision(ctx, tx, v); err != nil {
			return err
		}
		m := in.Model
		if action == "create" {
			if m.Status == "" {
				m.Status = "draft"
			}
			if err := m.validate(); err != nil {
				return err
			}
			raw, e := json.Marshal(m)
			if e != nil {
				return e
			}
			res, e := tx.ExecContext(ctx, `INSERT INTO public_pricing_catalog(model_id,protocol,tools,input_price_cny,cache_read_price_cny,output_price_cny,is_public,pricing_version,draft)
    VALUES($1,'','{}',0,0,0,false,0,$2)
    ON CONFLICT(model_id) DO UPDATE SET deleted_at=NULL,display_name='',family='',sort_order=0,
    input_price_cny=0,cache_read_price_cny=0,output_price_cny=0,cache_write_price_cny=0,protocol='',tools='{}',
    is_public=false,pricing_version=0,draft=excluded.draft,updated_at=now()
    WHERE public_pricing_catalog.deleted_at IS NOT NULL`, m.ID, raw)
			if e != nil {
				return e
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return fault(409, "model_exists")
			}
			return nil
		}
		var raw []byte
		err := tx.QueryRowContext(ctx, readModelRows+" AND p.model_id=$1 FOR UPDATE OF p", id).Scan(&raw)
		if err != nil {
			return queryError(err)
		}
		var current Model
		if err = json.Unmarshal(raw, &current); err != nil {
			return err
		}
		switch action {
		case "delete", "unpublish":
			current.Status = "draft"
			v++
			return publishModels(ctx, tx, operator, v, []Model{current}, action == "delete")
		case "routes":
			current.Routes = m.Routes
			m = current
		case "edit":
			if m.ID != "" && m.ID != id {
				return fault(422, "model_id_immutable")
			}
			m.ID = id
			if m.Routes == nil {
				m.Routes = current.Routes
			}
			if m.Status == "" {
				m.Status = current.Status
			}
		default:
			return fault(400, "invalid_action")
		}
		if err = m.validate(); err != nil {
			return err
		}
		if m.Status == "draft" && current.Status == "published" && action == "edit" {
			v++
			return publishModels(ctx, tx, operator, v, []Model{m}, false)
		}
		raw, err = json.Marshal(m)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE public_pricing_catalog SET draft=$2,updated_at=now() WHERE model_id=$1", id, raw)
		return err
	})
	if err == nil && v != in.Expected {
		s.invalidateCatalog(ctx, v)
	}
	return v, err
}

func (s *Store) PublishModels(ctx context.Context, operator int64, in ModelPublish) (int64, error) {
	v := in.Expected + 1
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		if err := lockRevision(ctx, tx, in.Expected); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, readModelRows+` AND (CASE WHEN $1::text[] IS NULL THEN p.draft IS NOT NULL ELSE p.model_id=ANY($1) END)
   ORDER BY p.model_id FOR UPDATE OF p`, pq.Array(in.IDs))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		var models []Model
		for rows.Next() {
			var raw []byte
			var m Model
			if err = rows.Scan(&raw); err != nil {
				return err
			}
			if err = json.Unmarshal(raw, &m); err != nil {
				return err
			}
			if in.IDs != nil {
				m.Status = "published"
			}
			if err = m.validate(); err != nil {
				return err
			}
			models = append(models, m)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		if len(models) == 0 || (in.IDs != nil && len(models) != len(in.IDs)) {
			return fault(422, "invalid_model_selection")
		}
		return publishModels(ctx, tx, operator, v, models, false)
	})
	if err == nil {
		s.invalidateCatalog(ctx, v)
	}
	return v, err
}

func publishModels(ctx context.Context, tx *sql.Tx, operator, v int64, models []Model, deleted bool) error {
	raw, err := json.Marshal(models)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO ob_catalog_publications(version,published_by,entries) VALUES($1,$2,$3)", v, operator, raw); err != nil {
		return err
	}
	for _, m := range models {
		protocol := "responses"
		if slices.Contains(m.Tools, "claude_code") {
			protocol = "messages"
			if len(m.Tools) > 1 {
				protocol = "messages / responses"
			}
		}
		// The desktop contract keeps its existing billing protocol enum. Freeze
		// the actual wire format alongside each version, including admin reprices.
		var chat bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT FROM ob_workbuddy_chat_models WHERE model_id=$1)", m.ID).Scan(&chat); err != nil {
			return err
		}
		if chat {
			if !slices.Equal(m.Tools, []string{"workbuddy"}) {
				return fault(422, "invalid_tool")
			}
			protocol = "chat/completions"
		}
		if _, err = tx.ExecContext(ctx, `UPDATE public_pricing_catalog SET display_name=$2,family=$3,tools=$4,sort_order=$5,
      input_price_cny=$6,cache_read_price_cny=$7,output_price_cny=$8,cache_write_price_cny=$9,protocol=$10,
      is_public=$11,pricing_version=$12,draft=NULL,updated_at=now(),deleted_at=CASE WHEN $13 THEN now() END WHERE model_id=$1`,
			m.ID, m.Name, m.Family, pq.Array(m.Tools), m.Sort, m.Input, m.Read, m.Output, m.Write, protocol, m.Status == "published", v, deleted); err != nil {
			return err
		}
		if deleted {
			continue
		}
		for _, r := range m.Routes {
			var exists bool
			if err = tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT FROM groups WHERE id=$1)", r.Group).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return fault(422, "invalid_model_route")
			}
			quote, e := json.Marshal(r.Cost)
			if e != nil {
				return e
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO ob_model_routes(model_id,pricing_version,group_id,upstream_model,priority,enabled,source_quote)
     VALUES($1,$2,$3,$4,$5,$6,$7)`, m.ID, v, r.Group, r.Upstream, r.Priority, r.Enabled, quote); err != nil {
				return err
			}
			if !r.Enabled || m.Status != "published" {
				continue
			}
			for _, tool := range m.Tools {
				if err = createModelTariff(ctx, tx, m, r, tool, v, quote, chat); err != nil {
					return err
				}
			}
		}
		if m.Status == "published" {
			var count int
			if err = tx.QueryRowContext(ctx, `SELECT count(DISTINCT t.tool) FROM ob_effective_routes e JOIN ob_tariff_versions t ON t.version=e.tariff_version
    WHERE t.model=$1 AND t.rules->>'catalog_version'=$2 AND e.enabled`, m.ID, strconv.FormatInt(v, 10)).Scan(&count); err != nil {
				return err
			}
			if count != len(m.Tools) {
				return fault(422, "model_unavailable")
			}
		}
	}
	_, err = tx.ExecContext(ctx, "UPDATE ob_catalog_revision SET version=$1", v)
	return err
}

func rateUnits(p string) string {
	whole, frac, _ := strings.Cut(p, ".")
	return strings.TrimLeft(whole+(frac + "00000000")[:8], "0")
}
func createModelTariff(ctx context.Context, tx *sql.Tx, m Model, r ModelRoute, tool string, v int64, quote []byte, chat bool) error {
	protocol := "responses"
	if tool == "claude_code" {
		protocol = "messages"
	}
	units := func(p string) string {
		val := rateUnits(p)
		if val == "" {
			return "0"
		}
		return val
	}
	read, write := units(m.Read), units(m.Write)
	bands, err := json.Marshal([]Band{{Input: units(m.Input), Output: units(m.Output), Read: &read, Writes: map[string]string{"5m": write, "1h": write}}})
	if err != nil {
		return err
	}
	overhead := int64(64)
	rules, err := json.Marshal(NativeRules{CatalogVersion: v, ChatCompletions: chat, InputOverhead: &overhead, InputPerByte: 1, MaxInput: 1 << 25, OpaqueAllowance: 1,
		OutputPolicy: OutputPolicy{Maximum: 65536, MinimumToolCap: 2048, Supports2048: true}})
	if err != nil {
		return err
	}
	version := "model/" + uuid.NewString()
	if _, err = tx.ExecContext(ctx, `INSERT INTO ob_tariff_versions(version,group_id,tool,protocol,model,purchase_unit,source_quote,
 exchange_rate,multiplier,retail_bands,rules,effective_at) VALUES($1,$2,$3,$4,$5,'CNY',$6,1,1,$7,$8,now())`, version, r.Group, tool, protocol, m.ID, quote, bands, rules); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO ob_routes(tariff_version,enabled,trial_available) VALUES($1,true,true)`, version); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ob_catalog_tariffs(base_version,pricing_version,tariff_version) VALUES ($1,$2,$1)`, version, v)
	return err
}
