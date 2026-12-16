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
	s.CatalogPublished(v)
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
		if cached, valid := t.(Tariff); valid {
			return cached, nil
		}
	}
	t, err := ParseTariff(raw)
	if err == nil {
		c.entries.Store(version, t)
	}
	return t, err
}

// A single broadcast per committed revision. Subscribers retain no database
// connection and a slow reader can jump directly to the latest revision.
type catalogFeed struct {
	sync.Mutex
	version int64
	changed chan struct{}
}

func (s *Store) CatalogPublished(v int64) {
	s.ResetPrices()
	f := &s.feed
	f.Lock()
	defer f.Unlock()
	if v <= f.version {
		return
	}
	f.version = v
	if f.changed != nil {
		close(f.changed)
		f.changed = nil
	}
}
func (s *Store) WatchCatalog() (int64, <-chan struct{}) {
	f := &s.feed
	f.Lock()
	defer f.Unlock()
	if f.changed == nil {
		f.changed = make(chan struct{})
	}
	return f.version, f.changed
}
func (s *Store) CatalogVersion(ctx context.Context) (int64, error) {
	var v int64
	err := s.db.QueryRowContext(ctx, "SELECT version FROM ob_catalog_revision").Scan(&v)
	return v, err
}
