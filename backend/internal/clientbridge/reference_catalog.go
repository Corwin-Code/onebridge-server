package clientbridge

import (
	"context"
	"sync"
)

// Only immutable tariffs are cached. Live eligibility and the selected revision
// are checked in PostgreSQL at admission, even if a notification is missed.
type priceCache struct {
	entries sync.Map // immutable tariff_version -> Tariff
}

func (s *Store) ResetPrices()                             { s.prices.Store(&priceCache{}) }
func (s *Store) OnPublish(f func(context.Context, int64)) { s.priceNotify = f }
func (s *Store) invalidateCatalog(ctx context.Context, v int64) {
	s.ResetPrices()
	if s.priceNotify != nil {
		s.priceNotify(ctx, v)
	}
}

func (s *Store) price(version string, raw []byte) (Tariff, error) {
	c := s.prices.Load()
	if c == nil {
		s.prices.CompareAndSwap(nil, &priceCache{})
		c = s.prices.Load()
	}
	if t, ok := c.entries.Load(version); ok {
		return t.(Tariff), nil
	}
	t, err := ParseTariff(raw)
	if err == nil {
		c.entries.Store(version, t)
	}
	return t, err
}
