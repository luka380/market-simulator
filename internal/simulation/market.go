package simulation

import (
	"fmt"
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/pricing"
	"github.com/market-simulator/internal/repository"
)

// market is what the loop knows about the market at the start of a tick.
type market struct {
	now       time.Time
	listings  []model.Listing
	snapshots map[uint64]ListingSnapshot // of the listings that are open
	fair      map[uint64]float64
}

// observe loads the market and moves the fair values on.
func (s *SimulationLoop) observe(now time.Time) (*market, error) {
	listings, err := s.listingRepo.ListAll()
	if err != nil {
		return nil, fmt.Errorf("load listings: %w", err)
	}
	if err := s.learnSecurities(listings); err != nil {
		return nil, fmt.Errorf("load securities: %w", err)
	}
	best, err := s.obRepo.BestPrices()
	if err != nil {
		return nil, fmt.Errorf("load best prices: %w", err)
	}
	remaining, err := s.sessionTimes(listings, now)
	if err != nil {
		return nil, fmt.Errorf("load opening hours: %w", err)
	}

	m := &market{now: now, listings: listings, snapshots: make(map[uint64]ListingSnapshot, len(listings))}
	m.fair = s.fairValues.Update(now, listings, &s.securities)
	closing := s.closingTime()
	for _, l := range listings {
		left := remaining[l.ID]
		if left <= 0 {
			continue
		}
		ticks := s.priceTicks[l.ID]
		if len(ticks) == 0 && l.Price.IsPositive() {
			// Agents that look back need something to look at.
			ticks = slices.Repeat([]decimal.Decimal{l.Price}, 10)
			s.priceTicks[l.ID] = ticks
		}
		snapshot := ListingSnapshot{
			ListingID: l.ID, SecurityType: l.SecurityType,
			BestBid: best[l.ID].Bid, BestAsk: best[l.ID].Ask, LastPrice: l.Price,
			FairValue: decimal.NewFromFloat(m.fair[l.ID]).Round(8),
			Volume:    l.Volume, PriceTicks: ticks, Closing: left <= closing,
		}
		if l.SecurityType == "forex" {
			snapshot.Liquidity = s.securities.Forex[l.SecurityID].Liquidity
		}
		m.snapshots[l.ID] = snapshot
	}
	return m, nil
}

// learnSecurities loads the contracts and currency pairs, again whenever there
// is a listing of one that is not known yet.
func (s *SimulationLoop) learnSecurities(listings []model.Listing) error {
	known := &s.securities
	unknown := func(l model.Listing) bool {
		ok := true
		switch l.SecurityType {
		case "futures":
			_, ok = known.Futures[l.SecurityID]
		case "forex":
			_, ok = known.Forex[l.SecurityID]
		case "option":
			_, ok = known.Options[l.SecurityID]
		}
		return !ok
	}
	if !slices.ContainsFunc(listings, unknown) {
		return nil
	}
	futures, err := repository.NewFuturesRepository(s.db).ListAll()
	if err != nil {
		return err
	}
	pairs, err := repository.NewForexRepository(s.db).ListAll()
	if err != nil {
		return err
	}
	options, err := repository.NewOptionRepository(s.db).ListAll()
	if err != nil {
		return err
	}
	*known = pricing.Securities{
		Futures: make(map[uint64]model.FuturesContract, len(futures)),
		Forex:   make(map[uint64]model.ForexPair, len(pairs)),
		Options: make(map[uint64]model.Option, len(options)),
	}
	for _, f := range futures {
		known.Futures[f.ID] = f
	}
	for _, p := range pairs {
		known.Forex[p.ID] = p
	}
	for _, o := range options {
		known.Options[o.ID] = o
	}
	return nil
}

// sessionTimes returns how long each listing can still be traded today, zero if
// its exchange is closed. Without opening hours everything is open until the
// trading day ends at midnight UTC. Currencies are traded around the clock from
// Monday to Friday.
func (s *SimulationLoop) sessionTimes(listings []model.Listing, now time.Time) (map[uint64]time.Duration, error) {
	now = now.UTC()
	untilMidnight := now.Truncate(24 * time.Hour).Add(24 * time.Hour).Sub(now)
	left := make(map[uint64]time.Duration, len(listings))

	byExchange := make(map[uint64]time.Duration)
	hours, _ := s.settingRepo.Get("exchange_hours_enabled")
	if hours == "true" {
		exchanges, err := s.exchangeRepo.ListAll()
		if err != nil {
			return nil, err
		}
		for i := range exchanges {
			byExchange[exchanges[i].ID] = UntilClose(&exchanges[i], now)
		}
	}
	for _, l := range listings {
		switch {
		case hours != "true":
			left[l.ID] = untilMidnight
		case l.SecurityType != "forex":
			left[l.ID] = byExchange[l.ExchangeID]
		case now.Weekday() != time.Saturday && now.Weekday() != time.Sunday:
			left[l.ID] = untilMidnight
		}
	}
	return left, nil
}

// Day traders begin to sell half an hour before the trading day ends. If ticks
// are far apart they begin two ticks before, but not earlier than 6 hours.
const (
	usualClosingTime   = 30 * time.Minute
	longestClosingTime = 6 * time.Hour
)

func (s *SimulationLoop) closingTime() time.Duration {
	return min(max(usualClosingTime, 2*s.marketTimePerTick), longestClosingTime)
}
