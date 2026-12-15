package clientbridge

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// StatementScope pins one reviewed rate band and dispatch identity. A key
// display name narrows a search but cannot prove the identity of a request.
type StatementScope struct {
	Account  int64     `json:"supplier_account_id"`
	Version  string    `json:"tariff_version"`
	Model    string    `json:"model"`
	Label    string    `json:"key_name"`
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	Window   int       `json:"window_seconds"`
	Currency string    `json:"currency"`
	Input    string    `json:"input_per_million"`
	Read     string    `json:"cache_read_per_million"`
	Output   string    `json:"output_per_million"`
}

type StatementReview struct {
	Currency   string          `json:"currency"`
	Lines      []StatementLine `json:"lines"`
	Excluded   int             `json:"out_of_scope_rows"`
	Missing    int             `json:"attempts_without_candidate"`
	Incomplete int             `json:"attempts_without_usage"`
	Total      string          `json:"billed_total"`
}

type StatementLine struct {
	Row        int    `json:"csv_row"`
	Billed     string `json:"billed"`
	Expected   string `json:"expected,omitempty"`
	Difference string `json:"difference,omitempty"`
	Result     string `json:"result"`
	Attempt    string `json:"candidate_attempt_id,omitempty"`
}

type auditSample struct {
	Attempt  string    `json:"attempt_id"`
	Account  int64     `json:"supplier_account_id"`
	Version  string    `json:"tariff_version"`
	Model    string    `json:"model"`
	Protocol string    `json:"final_protocol"`
	At       time.Time `json:"dispatched_at"`
	Input    *int64    `json:"input_tokens"`
	Read     *int64    `json:"cache_read_tokens"`
	Output   *int64    `json:"output_tokens"`
}

type usageCounts struct{ total, read, output int64 }
type candidate struct {
	at time.Time
	id string
	// Number of statement rows whose candidate interval starts/ends here.
	change int
	row    int
}

var statementAmount = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,8})?$`)
var statementTokens = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})$`)

func (s StatementScope) contains(t time.Time) bool { return !t.Before(s.Start) && t.Before(s.End) }

func (s StatementScope) attempts(raw []byte, report *StatementReview) (map[usageCounts][]candidate, error) {
	var samples []auditSample
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if uniqueKeys(decoder, 0) != nil || json.Unmarshal(raw, &samples) != nil || samples == nil || len(samples) > 10000 {
		return nil, errPrivate
	}
	seen := map[string]bool{}
	groups := map[usageCounts][]candidate{}
	for _, a := range samples {
		if !validUUID(a.Attempt) || seen[a.Attempt] || a.At.IsZero() || a.Account <= 0 || a.Version == "" || a.Protocol != "responses" || !routeModel.MatchString(a.Model) {
			return nil, errPrivate
		}
		seen[a.Attempt] = true
		if a.Account != s.Account || a.Version != s.Version || a.Model != s.Model || !s.contains(a.At) {
			continue
		}
		if a.Input == nil || a.Output == nil || a.Read == nil {
			report.Incomplete++
			continue
		}
		if *a.Read < 0 || *a.Input < *a.Read || *a.Output < 0 {
			return nil, errPrivate
		}
		key := usageCounts{*a.Input, *a.Read, *a.Output}
		groups[key] = append(groups[key], candidate{at: a.At, id: a.Attempt})
	}
	for _, g := range groups {
		sort.Slice(g, func(i, j int) bool { return g[i].at.Before(g[j].at) })
	}
	return groups, nil
}

// Count all eligible pairings, including those with price differences. Never
// break a tie by file order or allow two lines to claim the same attempt.
func (r *StatementReview) consider(g []candidate, at time.Time, window time.Duration) {
	idx := len(r.Lines) - 1
	line := &r.Lines[idx]
	lo := sort.Search(len(g), func(i int) bool { return !g[i].at.Before(at.Add(-window)) })
	hi := sort.Search(len(g), func(i int) bool { return g[i].at.After(at.Add(window)) })
	if lo == hi {
		return
	}
	g[lo].change++
	if hi < len(g) {
		g[hi].change--
	}
	if line.Result == "amount_mismatch" {
		return
	}
	line.Result = "ambiguous"
	if hi-lo > 1 {
		return
	}
	g[lo].row = idx + 1
}

func (r *StatementReview) classify(g []candidate) {
	count := 0
	for _, a := range g {
		count += a.change
		if count == 0 {
			r.Missing++
		}
		if a.row == 0 {
			continue
		}
		line := &r.Lines[a.row-1]
		if count != 1 {
			line.Result = "ambiguous"
			continue
		}
		line.Attempt = a.id
		line.Result = "candidate_only"
	}
}

func statementRate(rate string) *big.Rat {
	// All operands have already passed fixed-point lexical validation.
	value, _ := new(big.Rat).SetString(rate)
	return value
}

func (s StatementScope) expected(ordinary, read, output int64) string {
	amount := new(big.Rat)
	for _, part := range []struct {
		tokens int64
		rate   string
	}{{ordinary, s.Input}, {read, s.Read}, {output, s.Output}} {
		amount.Add(amount, new(big.Rat).Mul(big.NewRat(part.tokens, 1000000), statementRate(part.rate)))
	}
	return amount.FloatString(8)
}

// ReviewStatement is an offline comparison only. It takes no Store, database
// connection or transport and never produces a PilotStatement or settlement.
func ReviewStatement(s StatementScope, data, audit []byte) (*StatementReview, error) {
	if s.Account <= 0 || s.Version == "" || !routeModel.MatchString(s.Model) || strings.TrimSpace(s.Label) == "" ||
		s.Start.IsZero() || !s.End.After(s.Start) || s.Window < 1 || s.Window > 120 ||
		(s.Currency != "USD" && s.Currency != "CNY") || !positiveQuote(s.Input) || !quoteDecimal.MatchString(s.Read) || !positiveQuote(s.Output) ||
		len(data) > 16<<20 || len(audit) > 16<<20 || !utf8.Valid(data) || !utf8.Valid(audit) {
		return nil, errPrivate
	}
	r := &StatementReview{Currency: s.Currency, Lines: []StatementLine{}}
	groups, err := s.attempts(audit, r)
	if err != nil {
		return nil, err
	}
	reader := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	header, err := reader.Read()
	if err != nil {
		return nil, errPrivate
	}
	indexes := map[string]int{}
	cost := "Billed Cost (" + s.Currency + ")"
	for i, h := range header {
		if _, seen := indexes[h]; seen || h == "" || (strings.HasPrefix(h, "Billed Cost") && h != cost) {
			return nil, errPrivate
		}
		indexes[h] = i
	}
	fields := []string{"Time", "API Key Name", "Model", "Inbound Endpoint", "Input Tokens", "Cache Read Tokens", "Cache Creation Tokens", "Output Tokens", cost}
	for _, h := range fields {
		if _, ok := indexes[h]; !ok {
			return nil, errPrivate
		}
	}
	total := new(big.Rat)
	for row := 2; ; row++ {
		record, e := reader.Read()
		if e == io.EOF {
			break
		}
		if e != nil || row > 10001 {
			return nil, errPrivate
		}
		get := func(k string) string { return record[indexes[k]] }
		at, e := time.Parse(time.RFC3339Nano, get("Time"))
		if e != nil {
			return nil, errPrivate
		}
		if !s.contains(at) || get("API Key Name") != s.Label || get("Model") != s.Model || get("Inbound Endpoint") != "/v1/responses" {
			r.Excluded++
			continue
		}
		var tokens [4]int64
		for i, h := range fields[4:8] {
			if !statementTokens.MatchString(get(h)) {
				return nil, errPrivate
			}
			tokens[i], _ = strconv.ParseInt(get(h), 10, 64)
		}
		if !statementAmount.MatchString(get(cost)) {
			return nil, errPrivate
		}
		charged := statementRate(get(cost))
		total.Add(total, charged)
		line := StatementLine{Row: row, Billed: charged.FloatString(8), Result: "no_candidate"}
		ordinary, read, write, output := tokens[0], tokens[1], tokens[2], tokens[3]
		if write > 0 {
			line.Result = "unsupported_cache_write"
			r.Lines = append(r.Lines, line)
			continue
		}
		line.Expected = s.expected(ordinary, read, output)
		delta := new(big.Rat).Sub(charged, statementRate(line.Expected))
		line.Difference = delta.FloatString(8)
		if delta.Sign() != 0 {
			line.Result = "amount_mismatch"
		}
		r.Lines = append(r.Lines, line)
		r.consider(groups[usageCounts{ordinary + read, read, output}], at, time.Duration(s.Window)*time.Second)
	}
	for _, g := range groups {
		r.classify(g)
	}
	r.Total = total.FloatString(8)
	return r, nil
}
