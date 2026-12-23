// Package cache keeps what clients ask for most often in Redis: the figures of
// a listing, its order book, and which bank an API key belongs to.
//
// The database stays the only source of truth. Everything is deleted here as
// soon as it changes and expires after a short time anyway. Without Redis, or
// while it does not answer, every lookup misses and the service reads the
// database as before.
package cache

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/orderbook"
	"github.com/market-simulator/internal/repository"
)

const (
	// marketTTL limits how long a figure can be out of date if it changes in the
	// moment in which it is stored.
	marketTTL = 5 * time.Second
	bankTTL   = 5 * time.Minute
	// timeout is short, because the database answers quickly too.
	timeout = 100 * time.Millisecond
	// pause is how long Redis is left alone after an error.
	pause = 5 * time.Second
)

// Cache is safe for concurrent use. A nil *Cache is valid and always empty.
type Cache struct {
	client  *redis.Client
	retryAt atomic.Int64 // Unix nanoseconds
}

// New returns a cache on the Redis server at addr, or nil if addr is empty. It
// connects on first use.
func New(addr, password string) *Cache {
	if addr == "" {
		return nil
	}
	return &Cache{client: redis.NewClient(&redis.Options{
		Addr: addr, Password: password,
		DialTimeout: timeout, ReadTimeout: timeout, WriteTimeout: timeout, MaxRetries: -1,
	})}
}

// Close ends the connections.
func (c *Cache) Close() {
	if c != nil {
		_ = c.client.Close()
	}
}

// do runs one command unless Redis has just failed. It reports success.
func (c *Cache) do(command func(context.Context) error) bool {
	if c == nil || time.Now().UnixNano() < c.retryAt.Load() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*timeout)
	defer cancel()
	err := command(ctx)
	if err != nil && !errors.Is(err, redis.Nil) {
		c.retryAt.Store(time.Now().Add(pause).UnixNano())
		log.Printf("WARN: cache: %v; using only the database for %s", err, pause)
	}
	return err == nil
}

func (c *Cache) get(key, field string, into any) bool {
	var data []byte
	return c.do(func(ctx context.Context) (err error) {
		data, err = c.client.HGet(ctx, key, field).Bytes()
		return err
	}) && json.Unmarshal(data, into) == nil
}

func (c *Cache) set(key, field string, value any, ttl time.Duration) {
	data, err := json.Marshal(value)
	if err != nil {
		log.Printf("WARN: cache: %s: %v", key, err)
		return
	}
	c.do(func(ctx context.Context) error {
		_, err := c.client.TxPipelined(ctx, func(p redis.Pipeliner) error {
			p.HSet(ctx, key, field, data)
			p.Expire(ctx, key, ttl)
			return nil
		})
		return err
	})
}

func (c *Cache) remove(keys ...string) {
	c.do(func(ctx context.Context) error { return c.client.Del(ctx, keys...).Err() })
}

func listingKey(id uint64) string { return "market:listing:" + strconv.FormatUint(id, 10) }
func bookKey(id uint64) string    { return "market:book:" + strconv.FormatUint(id, 10) }

// Listing fills in what SetListing stored. It reports whether there was anything.
func (c *Cache) Listing(id uint64, into any) bool  { return c.get(listingKey(id), "data", into) }
func (c *Cache) SetListing(id uint64, listing any) { c.set(listingKey(id), "data", listing, marketTTL) }

// Book fills in the order book that SetBook stored for this depth.
func (c *Cache) Book(listingID uint64, depth int, into any) bool {
	return c.get(bookKey(listingID), strconv.Itoa(depth), into)
}

func (c *Cache) SetBook(listingID uint64, depth int, book any) {
	c.set(bookKey(listingID), strconv.Itoa(depth), book, marketTTL)
}

// Listen deletes whatever the matching engine changes. Call it before trading
// starts.
func (c *Cache) Listen(engine *orderbook.Engine) {
	if c == nil {
		return
	}
	engine.OnTrade(func(t model.Trade) { c.remove(listingKey(t.ListingID), bookKey(t.ListingID)) })
	engine.OnBookChange(func(listingID uint64, _ []orderbook.BookChange) { c.remove(bookKey(listingID)) })
	engine.OnPriceChange(func(listings []model.Listing) {
		keys := make([]string, 0, 2*len(listings))
		for _, l := range listings {
			keys = append(keys, listingKey(l.ID), bookKey(l.ID))
		}
		c.remove(keys...)
	})
}

// Banks finds the bank that owns an API key.
type Banks struct {
	Repo  *repository.BankRepository
	Cache *Cache
}

// FindByAPIKey returns the bank that owns the key. Only the hash of the key is
// sent to Redis.
func (b Banks) FindByAPIKey(key string) (*model.Bank, error) {
	name := "market:bank:" + model.HashAPIKey(key)
	var bank model.Bank
	if b.Cache.get(name, "data", &bank) {
		return &bank, nil
	}
	found, err := b.Repo.FindByAPIKey(key)
	if err != nil {
		return nil, err
	}
	b.Cache.set(name, "data", found, bankTTL)
	return found, nil
}
