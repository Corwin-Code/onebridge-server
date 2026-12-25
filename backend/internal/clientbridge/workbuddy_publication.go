package clientbridge

import (
	"context"
	"database/sql"
	"encoding/json"
)

// WorkBuddyPublication never chooses a group by display name or borrows a
// GPT account. Both group IDs are an explicit operator decision.
type WorkBuddyPublication struct {
	Expected int64  `json:"expected_version"`
	Action   string `json:"action"`
	Gemini   int64  `json:"gemini_group_id,omitempty"`
	DeepSeek int64  `json:"deepseek_group_id,omitempty"`
}

// PublishWorkBuddy binds and publishes the four rows in one catalog revision.
// Rollback appends a withdrawal; previous prices, attempts and bills stay valid.
func (s *Store) PublishWorkBuddy(ctx context.Context, operator int64, in WorkBuddyPublication) (int64, error) {
	publish := in.Action == "publish"
	if (publish && (in.Gemini <= 0 || in.DeepSeek <= 0)) ||
		(!publish && (in.Action != "withdraw" || in.Gemini != 0 || in.DeepSeek != 0)) {
		return 0, fault(422, "invalid_model_selection")
	}
	next := in.Expected + 1
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		if err := lockRevision(ctx, tx, in.Expected); err != nil {
			return err
		}
		if publish {
			// A fresh installation may have run the migration before its first
			// publication. Retired display-only imports can reuse their identity.
			if _, err := tx.ExecContext(ctx, `INSERT INTO public_pricing_catalog
                (model_id,display_name,family,sort_order,protocol,tools,input_price_cny,
                 cache_read_price_cny,output_price_cny,is_public,pricing_version)
                SELECT model_id,display_name,family,sort_order,protocol,tools,input_price_cny,
                       cache_read_price_cny,output_price_cny,false,0
                FROM ob_workbuddy_chat_models ON CONFLICT(model_id) DO NOTHING`); err != nil {
				return err
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT d.model_id,d.display_name,d.family,d.sort_order,
          d.input_price_cny::text,d.cache_read_price_cny::text,d.output_price_cny::text,d.upstream_model,
          p.status='published',p.draft IS NOT NULL,p.pricing_version,
          CASE WHEN p.deleted_at IS NULL THEN
             (p.display_name,p.family,p.protocol,p.tools,p.sort_order,p.input_price_cny,
              p.cache_read_price_cny,p.output_price_cny,p.cache_write_price_cny) =
             (d.display_name,d.family,d.protocol,d.tools,d.sort_order,d.input_price_cny,
              d.cache_read_price_cny,d.output_price_cny,0)
          ELSE NOT EXISTS (SELECT FROM ob_model_routes r WHERE r.model_id=d.model_id) END
          FROM ob_workbuddy_chat_models d JOIN public_pricing_catalog p USING(model_id)
          ORDER BY d.sort_order FOR UPDATE OF p`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		var models []Model
		for rows.Next() {
			var m Model
			var upstream string
			var published, pending, defaults bool
			var version int64
			if err = rows.Scan(&m.ID, &m.Name, &m.Family, &m.Sort, &m.Input, &m.Read, &m.Output, &upstream, &published, &pending, &version, &defaults); err != nil {
				return err
			}
			// Do not overwrite local pricing decisions, including saved drafts.
			if pending || published == publish || (publish && !defaults) || (!publish && version != in.Expected) {
				return fault(409, "model_state_changed")
			}
			if publish {
				group := map[string]int64{"Gemini": in.Gemini, "DeepSeek": in.DeepSeek}[m.Family]
				m.Tools = []string{"workbuddy"}
				m.Status = "published"
				// The reference list has no cache write price. The query above
				// compares the published row against the same zero.
				m.Write = "0"
				m.Routes = []ModelRoute{{Group: group, Upstream: upstream, Priority: 1, Enabled: true}}
				if err = m.validate(); err != nil {
					return err
				}
			}
			models = append(models, m)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		if len(models) != 4 {
			return fault(409, "model_state_changed")
		}
		if !publish {
			// Preserve the actual current bindings and prices in each draft,
			// even when an account has become unavailable since publication.
			for i, m := range models {
				var b []byte
				if err = tx.QueryRowContext(ctx, readModelRows+" AND p.model_id=$1", m.ID).Scan(&b); err != nil {
					return err
				}
				if err = json.Unmarshal(b, &models[i]); err != nil {
					return err
				}
				models[i].Status = "draft"
			}
		}
		return publishModels(ctx, tx, operator, next, models, false)
	})
	if err != nil {
		return 0, err
	}
	s.invalidateCatalog(ctx, next)
	return next, nil
}
