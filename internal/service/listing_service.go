package service

import (
	"time"

	"github.com/market-simulator/internal/cache"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
	"github.com/shopspring/decimal"
)

// EnrichedListing adds human-readable fields (ticker, exchange name) to a Listing.
type EnrichedListing struct {
	ID             uint64          `json:"id"`
	SecurityID     uint64          `json:"security_id"`
	SecurityType   string          `json:"security_type"`
	Ticker         string          `json:"ticker"`
	ExchangeID     uint64          `json:"exchange_id"`
	ExchangeName   string          `json:"exchange_name"`
	Price          decimal.Decimal `json:"price"`
	LastTradePrice decimal.Decimal `json:"last_trade_price"`
	Open           decimal.Decimal `json:"open"`
	High           decimal.Decimal `json:"high"`
	Low            decimal.Decimal `json:"low"`
	PreviousClose  decimal.Decimal `json:"previous_close"`
	Change         decimal.Decimal `json:"change"`
	Volume         int64           `json:"volume"`
	LastRefresh    time.Time       `json:"last_refresh"`
	ExpiredAt      *time.Time      `json:"expired_at,omitempty"`
}

type ListingService struct {
	listingRepo  *repository.ListingRepository
	exchangeRepo *repository.ExchangeRepository
	cache        *cache.Cache
}

func NewListingService(listingRepo *repository.ListingRepository, exchangeRepo *repository.ExchangeRepository, cache *cache.Cache) *ListingService {
	return &ListingService{listingRepo: listingRepo, exchangeRepo: exchangeRepo, cache: cache}
}

func (s *ListingService) ListListings(page, perPage int, filters repository.ListingFilters) ([]EnrichedListing, int64, error) {
	listings, total, err := s.listingRepo.ListPaginated(page, perPage, filters)
	if err != nil {
		return nil, 0, err
	}
	enriched, err := s.enrich(listings...)
	return enriched, total, err
}

func (s *ListingService) GetByID(id uint64) (*EnrichedListing, error) {
	var cached EnrichedListing
	if s.cache.Listing(id, &cached) {
		return &cached, nil
	}
	listing, err := s.listingRepo.GetByID(id)
	if err != nil {
		return nil, err
	}
	enriched, err := s.enrich(*listing)
	if err != nil {
		return nil, err
	}
	s.cache.SetListing(id, enriched[0])
	return &enriched[0], nil
}

func (s *ListingService) GetDailyPrices(listingID uint64, days int) ([]model.ListingDailyPrice, error) {
	return s.listingRepo.GetDailyPrices(listingID, days)
}

// enrich adds the ticker and the exchange's acronym to each listing.
func (s *ListingService) enrich(listings ...model.Listing) ([]EnrichedListing, error) {
	tickers, err := s.listingRepo.Tickers(listings...)
	if err != nil {
		return nil, err
	}
	exchanges, err := s.exchangeRepo.ListAll()
	if err != nil {
		return nil, err
	}
	acronyms := make(map[uint64]string, len(exchanges))
	for _, e := range exchanges {
		acronyms[e.ID] = e.Acronym
	}

	result := make([]EnrichedListing, 0, len(listings))
	for _, l := range listings {
		result = append(result, EnrichedListing{
			ID:             l.ID,
			SecurityID:     l.SecurityID,
			SecurityType:   l.SecurityType,
			Ticker:         tickers[l.ID],
			ExchangeID:     l.ExchangeID,
			ExchangeName:   acronyms[l.ExchangeID],
			Price:          l.Price,
			LastTradePrice: l.LastTradePrice,
			Open:           l.Open,
			High:           l.High,
			Low:            l.Low,
			PreviousClose:  l.PreviousClose,
			Change:         l.Change,
			Volume:         l.Volume,
			LastRefresh:    l.LastRefresh,
			ExpiredAt:      l.ExpiredAt,
		})
	}
	return result, nil
}
