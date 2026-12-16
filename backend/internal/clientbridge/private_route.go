package clientbridge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
)

// These rates are expressed per million tokens, net of discounts. The first
// profile only supports standard Responses requests without a separate write fee.
type PrivateQuote struct {
	Unit     string `json:"currency"`
	Exchange string `json:"exchange_rate"`
	Input    string `json:"input_per_million"`
	Read     string `json:"cache_read_per_million"`
	Output   string `json:"output_per_million"`
	Write    string `json:"cache_write_per_million"`
	Evidence string `json:"evidence_sha256"`
}

type PrivateRoute struct {
	Group   int64        `json:"group_id"`
	User    int64        `json:"user_id"`
	Binding string       `json:"binding_id"`
	Tool    string       `json:"tool"`
	Model   string       `json:"model"`
	Pricing int64        `json:"pricing_version"`
	Rules   NativeRules  `json:"rules"`
	Quote   PrivateQuote `json:"quote"`
}

type RouteCheck struct {
	Base      string `json:"base_version"`
	Snapshot  string `json:"tariff_version"`
	Published int64  `json:"pricing_version"`
	Installed bool   `json:"installed"`
	Enabled   bool   `json:"enabled"`
	Effective bool   `json:"effective"`
}

var (
	routeModel    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,199}$`)
	routeOrigin   = regexp.MustCompile(`^https://([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	quoteDecimal  = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,12})?$`)
	privateDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)
	errPrivate    = errors.New("private route evidence rejected")
)

// DecodeOperatorInput also rejects duplicates at any depth and trailing values.
func DecodeOperatorInput(raw []byte, v any) error {
	if _, err := decodeObject(raw); err != nil {
		return errPrivate
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		return errPrivate
	}
	return nil
}

func positiveQuote(s string) bool {
	return quoteDecimal.MatchString(s) && strings.Trim(s, "0.") != ""
}

func (p PrivateRoute) valid() bool {
	r, q := p.Rules, p.Quote
	return p.Group > 0 && p.User > 0 && validUUID(p.Binding) && p.Pricing > 0 && routeModel.MatchString(p.Model) &&
		(p.Tool == "codex_cli" || p.Tool == "workbuddy") &&
		r.AccountID > 0 && len(r.Origin) <= 261 && routeOrigin.MatchString(r.Origin) &&
		r.InputOverhead != nil && *r.InputOverhead >= 0 && r.InputPerByte > 0 && r.InputPerByte <= 64 &&
		r.MaxInput > 0 && r.MaxInput <= 1<<30 && r.OpaqueAllowance >= 0 && r.OpaqueAllowance <= r.MaxInput &&
		r.CatalogVersion == 0 && !r.Bearer && !r.NoCache && len(r.AllowedBetas) == 0 && r.PilotBinding == "" &&
		(r.Maximum == 4096 || r.Maximum == 2048 && r.Supports2048) &&
		(r.MinimumToolCap == 4096 || r.MinimumToolCap == 2048 && r.Supports2048) && r.MinimumToolCap <= r.Maximum &&
		privateDigest.MatchString(q.Evidence) && (q.Unit == "CNY" && q.Exchange == "1" || q.Unit == "USD" && positiveQuote(q.Exchange)) &&
		positiveQuote(q.Input) && positiveQuote(q.Output) && quoteDecimal.MatchString(q.Read) && q.Write == "0"
}

// No credential leaves PostgreSQL. Replacing the key changes the identity of
// the reviewed route even if the account ID was reused.
func (p PrivateRoute) material(ctx context.Context, tx *sql.Tx, apply bool) (bands, key []byte, err error) {
	query := `SELECT round(c.input_price_cny*100000000)::bigint::text,
 round(c.cache_read_price_cny*100000000)::bigint::text,round(c.output_price_cny*100000000)::bigint::text,
 a.key_digest
 FROM public_pricing_catalog c JOIN ob_catalog_publications pub ON pub.version=c.pricing_version
 JOIN ob_pilot_candidates a ON a.model_allowlist=jsonb_build_object('enabled',true,'models',jsonb_build_array(c.model_id))
 WHERE c.is_public AND c.model_id=$1 AND c.pricing_version=$2
 AND (SELECT count(*) FROM jsonb_to_recordset(pub.entries) AS item(model_id text,is_public boolean,
  input_price_cny numeric,cache_read_price_cny numeric,output_price_cny numeric)
  WHERE item.model_id=c.model_id AND item.is_public AND item.input_price_cny=c.input_price_cny
  AND item.cache_read_price_cny=c.cache_read_price_cny AND item.output_price_cny=c.output_price_cny)=1
 AND c.input_price_cny>0 AND c.output_price_cny>0 AND a.group_id=$3
 AND a.user_id=$4 AND a.binding_id=$5 AND a.tool=$6 AND a.account_id=$7 AND a.origin=$8`
	if apply {
		query += ` FOR SHARE OF c`
	}
	var b Band
	var read string
	err = tx.QueryRowContext(ctx, query, p.Model, p.Pricing, p.Group, p.User, p.Binding, p.Tool, p.Rules.AccountID, p.Rules.Origin).Scan(&b.Input, &read, &b.Output, &key)
	if err != nil {
		return nil, nil, err
	}
	b.Read = &read
	bands, err = json.Marshal([]Band{b})
	if err != nil {
		return nil, nil, err
	}
	tariff, err := ParseTariff(bands)
	if err != nil {
		return nil, nil, err
	}
	_, err = tariff.UpperBound(p.Rules.MaxInput, p.Rules.Maximum)
	return bands, key, err
}

// ConfigurePrivateRoute locks the catalog before creating both immutable
// snapshots and their publication edge. Reapplying never changes any switch.
func ConfigurePrivateRoute(ctx context.Context, db *sql.DB, p PrivateRoute, apply bool) (RouteCheck, error) {
	var v RouteCheck
	if !p.valid() {
		return v, errPrivate
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: !apply})
	if err != nil {
		return v, err
	}
	defer func() { _ = tx.Rollback() }()
	if apply {
		if _, err = tx.ExecContext(ctx, `SELECT version FROM ob_catalog_revision FOR UPDATE`); err != nil {
			return v, err
		}
	}
	bands, key, err := p.material(ctx, tx, apply)
	if err != nil {
		return v, err
	}
	p.Rules.PilotBinding = p.Binding
	raw, err := json.Marshal(p)
	if err != nil {
		return v, err
	}
	digest := sha256.Sum256(bytes.Join([][]byte{raw, key, bands}, nil))
	sum := hex.EncodeToString(digest[:])
	v.Base = "private/" + sum
	v.Snapshot = "snapshot/" + sum
	v.Published = p.Pricing
	err = tx.QueryRowContext(ctx, `SELECT r.enabled,EXISTS(SELECT FROM ob_effective_routes e WHERE e.tariff_version=x.tariff_version AND e.enabled)
 FROM ob_routes r JOIN ob_pilot_routes x ON x.base_version=r.tariff_version WHERE x.base_version=$1 AND x.tariff_version=$2`, v.Base, v.Snapshot).Scan(&v.Enabled, &v.Effective)
	if err == nil {
		v.Installed = true
		return v, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return v, err
	}
	if !apply {
		return v, nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ob_tariff_versions(version,group_id,tool,protocol,model,purchase_unit,source_quote,exchange_rate,multiplier,retail_bands,rules,effective_at)
 SELECT id,$3,$4,'responses',$5,$6,$7::jsonb->'quote',$8,1,$9::jsonb,$7::jsonb->'rules',now() FROM (VALUES($1::text),($2::text)) s(id)`,
		v.Base, v.Snapshot, p.Group, p.Tool, p.Model, p.Quote.Unit, string(raw), p.Quote.Exchange, string(bands))
	if err != nil {
		return v, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO ob_routes(tariff_version) VALUES($1)`, v.Base); err != nil {
		return v, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO ob_catalog_tariffs(base_version,pricing_version,tariff_version) VALUES($1,$2,$3)`, v.Base, p.Pricing, v.Snapshot); err != nil {
		return v, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO ob_pilot_routes(base_version,tariff_version,user_id,binding_id,account_id,key_digest) VALUES($1,$2,$3,$4,$5,$6)`, v.Base, v.Snapshot, p.User, p.Binding, p.Rules.AccountID, key); err != nil {
		return v, err
	}
	if err = tx.Commit(); err != nil {
		return RouteCheck{}, err
	}
	v.Installed = true
	return v, nil
}

// Disable must work even after a price change, revocation or expiry.
func DisablePrivateRoute(ctx context.Context, db *sql.DB, base string) error {
	var disabled bool
	return db.QueryRowContext(ctx, `UPDATE ob_routes SET enabled=false,trial_available=false,active_test_allowed=false
 WHERE tariff_version=$1 AND EXISTS(SELECT FROM ob_pilot_routes WHERE base_version=$1)
 RETURNING NOT enabled`, base).Scan(&disabled)
}
