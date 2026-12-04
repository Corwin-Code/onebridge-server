package clientbridge

import "testing"

func TestRetailTariff(t *testing.T) {
	rate, e := ParseTariff([]byte(`[{"max_context_tokens_inclusive":null,"input_units_per_million":"1080000000","output_units_per_million":"3240000000","cache_read_units_per_million":"108000000","cache_write_units_per_million_by_ttl":{"5m":"2160000000"}}]`))
	if e != nil {
		t.Fatal(e)
	}
	for _, ex := range []struct{ cap, want int64 }{{2048, 6635520}, {4096, 13271040}} {
		n, e := rate.UpperBound(0, ex.cap)
		if n != ex.want || e != nil {
			t.Fatal(n, e)
		}
	}
	p := OutputPolicy{Maximum: 32000, MinimumToolCap: 2048, Supports2048: true}
	cap, h, e := rate.Choose(0, 3072, 0, 100000000, p, true, true)
	if cap != 3072 || h <= 0 || e != nil {
		t.Fatal(cap, h, e)
	}
	cap, _, e = rate.Choose(0, 0, 0, 7000000, p, true, true)
	if cap != 2048 || e != nil {
		t.Fatal(cap, e)
	}
	if _, _, e = rate.Choose(0, 256, 1024, 300000000, p, true, true); e == nil {
		t.Fatal("thinking budget clipped")
	}
	if _, _, e = rate.Choose(500000, 4096, 0, 300000000, p, true, true); e == nil {
		t.Fatal("unfunded input")
	}
	c, s, e := rate.Actual(Tokens{Uncached: 4, Read: 3, Output: 2, Writes: map[string]int64{"5m": 1}})
	if e != nil || c != 13284 || s != 1836 {
		t.Fatal(c, s, e)
	}
}
