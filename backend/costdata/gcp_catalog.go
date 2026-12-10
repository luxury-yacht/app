package costdata

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"
	"time"
)

const (
	// gcpCatalogReadTimeout bounds one whole catalog read.
	gcpCatalogReadTimeout = 2 * time.Minute
	// gcpCatalogRetryDelay spaces refreshes of a stale catalog after one fails.
	gcpCatalogRetryDelay = time.Minute
)

// GCPCatalogCache keeps each API key's Compute Engine rates. The catalog has
// no filter, so a read is the whole Compute Engine price list (about 45 MB):
// one read runs per key at a time, detached from the deadline of the lookup
// that started it, and a stale catalog keeps answering while a newer read
// runs. Keys are kept only as hashes.
type GCPCatalogCache struct {
	maxAge time.Duration
	now    func() time.Time

	mu       sync.Mutex
	catalogs map[[sha256.Size]byte]*gcpCatalog
}

// gcpCatalog is one key's last good read and the read in flight.
type gcpCatalog struct {
	rates   gcpRates
	readAt  time.Time
	retryAt time.Time
	reading *gcpCatalogRead
}

// gcpCatalogRead is one catalog read; its result is set before done closes.
type gcpCatalogRead struct {
	done  chan struct{}
	rates gcpRates
	err   error
}

// NewGCPCatalogCache keeps each key's catalog for maxAge before reading it
// again.
func NewGCPCatalogCache(maxAge time.Duration) *GCPCatalogCache {
	return &GCPCatalogCache{maxAge: maxAge, now: time.Now, catalogs: map[[sha256.Size]byte]*gcpCatalog{}}
}

// rates returns the key's saved rates, starting a refresh when they are
// stale, or waits for the first read until ctx ends.
func (cache *GCPCatalogCache) rates(ctx context.Context, apiKey string, read func(context.Context) (gcpRates, error)) (gcpRates, error) {
	cache.mu.Lock()
	catalog := cache.catalogFor(apiKey)
	if catalog.rates != nil {
		now := cache.now()
		if catalog.reading == nil && now.Sub(catalog.readAt) >= cache.maxAge && !now.Before(catalog.retryAt) {
			cache.startRead(catalog, read)
		}
		rates := catalog.rates
		cache.mu.Unlock()
		return rates, nil
	}
	if catalog.reading == nil {
		cache.startRead(catalog, read)
	}
	inFlight := catalog.reading
	cache.mu.Unlock()
	select {
	case <-inFlight.done:
		return inFlight.rates, inFlight.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (cache *GCPCatalogCache) catalogFor(apiKey string) *gcpCatalog {
	id := sha256.Sum256([]byte(apiKey))
	catalog, ok := cache.catalogs[id]
	if !ok {
		catalog = &gcpCatalog{}
		cache.catalogs[id] = catalog
	}
	return catalog
}

// startRead reads the catalog in the background; the caller holds cache.mu.
func (cache *GCPCatalogCache) startRead(catalog *gcpCatalog, read func(context.Context) (gcpRates, error)) {
	inFlight := &gcpCatalogRead{done: make(chan struct{})}
	catalog.reading = inFlight
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gcpCatalogReadTimeout)
		defer cancel()
		inFlight.rates, inFlight.err = read(ctx)
		cache.mu.Lock()
		cache.finishRead(catalog, inFlight)
		cache.mu.Unlock()
		close(inFlight.done)
	}()
}

// finishRead saves a good read. A read the key is refused for drops the saved
// rates, so the next lookup reports the failure; any other failure keeps them
// and waits before the next refresh.
func (cache *GCPCatalogCache) finishRead(catalog *gcpCatalog, read *gcpCatalogRead) {
	catalog.reading = nil
	now := cache.now()
	switch {
	case read.err == nil:
		catalog.rates, catalog.readAt, catalog.retryAt = read.rates, now, time.Time{}
	case errors.Is(read.err, ErrCredentials) || errors.Is(read.err, ErrAccessDenied):
		catalog.rates = nil
	default:
		catalog.retryAt = now.Add(gcpCatalogRetryDelay)
	}
}
