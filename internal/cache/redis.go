package cache

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/market-simulator/internal/model"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
)

type OrderBookSummary struct {
	BestBid  string `json:"best_bid"`
	BestAsk  string `json:"best_ask"`
	BidDepth int    `json:"bid_depth"`
	AskDepth int    `json:"ask_depth"`
	Spread   string `json:"spread"`
}

type RedisCache struct {
	client *redis.Client
}

func NewRedisCache(addr, password string, db int) (*RedisCache, error) {
	client := redis.NewClient(&redis.Options{
		Addr:     addr,
		Password: password,
		DB:       db,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := client.Ping(ctx).Err(); err != nil {
		return nil, fmt.Errorf("redis connection failed: %w", err)
	}

	return &RedisCache{client: client}, nil
}

func (c *RedisCache) SetListingPrice(listingID uint64, price decimal.Decimal) error {
	if c == nil {
		return nil
	}
	ctx := context.Background()
	return c.client.Set(ctx, fmt.Sprintf("listing:%d:price", listingID), price.String(), 5*time.Minute).Err()
}

func (c *RedisCache) GetListingPrice(listingID uint64) (decimal.Decimal, error) {
	if c == nil {
		return decimal.Zero, fmt.Errorf("no cache")
	}
	ctx := context.Background()
	val, err := c.client.Get(ctx, fmt.Sprintf("listing:%d:price", listingID)).Result()
	if err != nil {
		return decimal.Zero, err
	}
	return decimal.NewFromString(val)
}

func (c *RedisCache) SetOrderBookSummary(listingID uint64, summary OrderBookSummary) error {
	if c == nil {
		return nil
	}
	ctx := context.Background()
	data, err := json.Marshal(summary)
	if err != nil {
		return err
	}
	return c.client.Set(ctx, fmt.Sprintf("listing:%d:orderbook", listingID), data, 5*time.Minute).Err()
}

func (c *RedisCache) GetOrderBookSummary(listingID uint64) (*OrderBookSummary, error) {
	if c == nil {
		return nil, fmt.Errorf("no cache")
	}
	ctx := context.Background()
	val, err := c.client.Get(ctx, fmt.Sprintf("listing:%d:orderbook", listingID)).Result()
	if err != nil {
		return nil, err
	}
	var summary OrderBookSummary
	if err := json.Unmarshal([]byte(val), &summary); err != nil {
		return nil, err
	}
	return &summary, nil
}

func (c *RedisCache) CacheBankByKey(key string, bank *model.Bank) error {
	if c == nil {
		return nil
	}
	ctx := context.Background()
	data, err := json.Marshal(bank)
	if err != nil {
		return err
	}
	return c.client.Set(ctx, fmt.Sprintf("bank:key:%s", key), data, 30*time.Minute).Err()
}

func (c *RedisCache) GetBankByKey(key string) (*model.Bank, error) {
	if c == nil {
		return nil, fmt.Errorf("no cache")
	}
	ctx := context.Background()
	val, err := c.client.Get(ctx, fmt.Sprintf("bank:key:%s", key)).Result()
	if err != nil {
		return nil, err
	}
	var bank model.Bank
	if err := json.Unmarshal([]byte(val), &bank); err != nil {
		return nil, err
	}
	return &bank, nil
}

func (c *RedisCache) Close() error {
	if c == nil {
		return nil
	}
	return c.client.Close()
}
