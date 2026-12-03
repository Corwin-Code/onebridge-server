package clientbridge

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"strconv"
)

type Band struct {
	Max    *int64            `json:"max_context_tokens_inclusive"`
	Input  string            `json:"input_units_per_million"`
	Output string            `json:"output_units_per_million"`
	Read   *string           `json:"cache_read_units_per_million,omitempty"`
	Writes map[string]string `json:"cache_write_units_per_million_by_ttl,omitempty"`
}

type rateBand struct {
	end, input, output, read int64
	writes                   map[string]int64
}
type Tariff struct{ bands []rateBand }

var errTariff = errors.New("invalid tariff")

func exactRate(text string) (int64, error) {
	n, e := strconv.ParseInt(text, 10, 64)
	if e != nil || n < 0 || strconv.FormatInt(n, 10) != text {
		return 0, errTariff
	}
	return n, nil
}
func ParseTariff(raw []byte) (Tariff, error) {
	var inputs []Band
	var out Tariff
	if err := json.Unmarshal(raw, &inputs); err != nil || len(inputs) == 0 {
		return out, errTariff
	}
	var prev int64
	for i, b := range inputs {
		end := int64(math.MaxInt64)
		if b.Max != nil {
			end = *b.Max
		} else if i != len(inputs)-1 {
			return out, errTariff
		}
		if end <= prev {
			return out, errTariff
		}
		prev = end
		in, e := exactRate(b.Input)
		if e != nil {
			return out, e
		}
		o, e := exactRate(b.Output)
		if e != nil {
			return out, e
		}
		rb := rateBand{end: end, input: in, output: o, read: -1, writes: map[string]int64{}}
		if b.Read != nil {
			rb.read, e = exactRate(*b.Read)
			if e != nil {
				return out, e
			}
		}
		for ttl, v := range b.Writes {
			if ttl == "" {
				return out, errTariff
			}
			rate, e := exactRate(v)
			if e != nil {
				return out, e
			}
			rb.writes[ttl] = rate
		}
		out.bands = append(out.bands, rb)
	}
	return out, nil
}

type costSum struct{ n big.Int }

func (s *costSum) add(count, rate int64) {
	var product big.Int
	product.Mul(big.NewInt(count), big.NewInt(rate))
	s.n.Add(&s.n, &product)
}
func (s *costSum) units(ceiling bool) (int64, error) {
	rounding := int64(500000)
	if ceiling {
		rounding = 999999
	}
	n := new(big.Int).Add(&s.n, big.NewInt(rounding))
	n.Quo(n, big.NewInt(1000000))
	if !n.IsInt64() || n.Sign() < 0 {
		return 0, errTariff
	}
	return n.Int64(), nil
}

// UpperBound covers every reachable context band, including cold cache writes.
func (t Tariff) UpperBound(input, output int64) (int64, error) {
	if input < 0 || output <= 0 || len(t.bands) == 0 {
		return 0, errTariff
	}
	var highest int64
	for _, b := range t.bands {
		maxInput := max(b.input, b.read)
		for _, v := range b.writes {
			maxInput = max(maxInput, v)
		}
		var sum costSum
		sum.add(min(input, b.end), maxInput)
		sum.add(output, b.output)
		units, e := sum.units(true)
		if e != nil {
			return 0, e
		}
		highest = max(highest, units)
		if input <= b.end {
			return highest, nil
		}
	}
	return 0, errTariff
}

type Tokens struct {
	Uncached, Read, Output int64
	Writes                 map[string]int64
}

func (t Tariff) Actual(count Tokens) (charged, saved int64, err error) {
	if count.Uncached < 0 || count.Read < 0 || count.Output < 0 || count.Uncached > math.MaxInt64-count.Read {
		return 0, 0, errTariff
	}
	input := count.Uncached + count.Read
	for _, v := range count.Writes {
		if v < 0 || v > math.MaxInt64-input {
			return 0, 0, errTariff
		}
		input += v
	}
	for _, b := range t.bands {
		if input > b.end {
			continue
		}
		if count.Read > 0 && b.read < 0 {
			return 0, 0, errTariff
		}
		var cost, base costSum
		cost.add(count.Uncached, b.input)
		cost.add(count.Read, max(0, b.read))
		cost.add(count.Output, b.output)
		for ttl, n := range count.Writes {
			v, ok := b.writes[ttl]
			if !ok && n != 0 {
				return 0, 0, errTariff
			}
			cost.add(n, v)
		}
		base.add(input, b.input)
		base.add(count.Output, b.output)
		charged, err = cost.units(false)
		if err != nil {
			return 0, 0, err
		}
		ordinary, e := base.units(false)
		if e != nil {
			return 0, 0, e
		}
		return charged, ordinary - charged, nil
	}
	return 0, 0, errTariff
}

type OutputPolicy struct {
	Maximum        int64 `json:"maximum_output_tokens"`
	MinimumToolCap int64 `json:"minimum_tool_output_tokens"`
	Supports2048   bool  `json:"supports_2048"`
}

func (t Tariff) Choose(input, requested, thinking, available int64, permitted OutputPolicy, low, tools bool) (cap, hold int64, err error) {
	if input < 0 || available < 0 || requested < 0 || permitted.Maximum <= 0 || permitted.MinimumToolCap < 0 {
		return 0, 0, fault(503, "route_budget_unverified")
	}
	ceiling := permitted.Maximum
	if requested > 0 {
		ceiling = min(ceiling, requested)
	}
	if low {
		ceiling = min(ceiling, int64(4096))
	}
	floor := int64(1)
	if tools || thinking > 0 {
		floor = max(permitted.MinimumToolCap, int64(2048))
		if !permitted.Supports2048 {
			floor = max(floor, int64(4096))
		}
	}
	if thinking > 0 {
		if thinking < 1024 || thinking > math.MaxInt64-256 {
			return 0, 0, fault(422, "unsupported_budget_profile")
		}
		floor = max(floor, thinking+256)
	}
	if ceiling < floor {
		return 0, 0, fault(422, "unsupported_budget_profile")
	}
	caps := []int64{ceiling}
	if low && permitted.Supports2048 && ceiling > 2048 && floor <= 2048 {
		caps = append(caps, 2048)
	}
	for _, c := range caps {
		h, e := t.UpperBound(input, c)
		if e != nil || h <= 0 {
			return 0, 0, fault(503, "route_budget_unverified")
		}
		if h <= available {
			return c, h, nil
		}
	}
	return 0, 0, fault(402, "insufficient_budget")
}
