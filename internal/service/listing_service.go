package service

import (
	"time"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
	"github.com/shopspring/decimal"
)

// EnrichedListing adds human-readable fields (ticker, exchange name) to a Listing.
type EnrichedListing struct {
	ID           uint64          `json:"id"`
	SecurityID   uint64          `json:"security_id"`
	SecurityType string          `json:"security_type"`
	Ticker       string          `json:"ticker"`
	ExchangeID   uint64          `json:"exchange_id"`
	ExchangeName string          `json:"exchange_name"`
	Price        decimal.Decimal `json:"price"`
	High         decimal.Decimal `json:"high"`
	Low          decimal.Decimal `json:"low"`
	Change       decimal.Decimal `json:"change"`
	Volume       int64           `json:"volume"`
	LastRefresh  time.Time       `json:"last_refresh"`
}

type ListingService struct {
	listingRepo  *repository.ListingRepository
	stockRepo    *repository.StockRepository
	futuresRepo  *repository.FuturesRepository
	forexRepo    *repository.ForexRepository
	optionRepo   *repository.OptionRepository
	exchangeRepo *repository.ExchangeRepository
}

func NewListingService(
	listingRepo *repository.ListingRepository,
	stockRepo *repository.StockRepository,
	futuresRepo *repository.FuturesRepository,
	forexRepo *repository.ForexRepository,
	optionRepo *repository.OptionRepository,
	exchangeRepo *repository.ExchangeRepository,
) *ListingService {
	return &ListingService{
		listingRepo:  listingRepo,
		stockRepo:    stockRepo,
		futuresRepo:  futuresRepo,
		forexRepo:    forexRepo,
		optionRepo:   optionRepo,
		exchangeRepo: exchangeRepo,
	}
}

func (s *ListingService) ListListings(page, perPage int, filters repository.ListingFilters) ([]EnrichedListing, int64, error) {
	listings, total, err := s.listingRepo.ListPaginated(page, perPage, filters)
	if err != nil {
		return nil, 0, err
	}
	return s.enrichListings(listings), total, nil
}

func (s *ListingService) GetByID(id uint64) (*EnrichedListing, error) {
	listing, err := s.listingRepo.GetByID(id)
	if err != nil {
		return nil, err
	}
	enriched := s.enrichListing(listing)
	return &enriched, nil
}

func (s *ListingService) GetDailyPrices(listingID uint64, days int) ([]model.ListingDailyPrice, error) {
	return s.listingRepo.GetDailyPrices(listingID, days)
}

func (s *ListingService) enrichListings(listings []model.Listing) []EnrichedListing {
	result := make([]EnrichedListing, 0, len(listings))
	for _, l := range listings {
		result = append(result, s.enrichListing(&l))
	}
	return result
}

func (s *ListingService) enrichListing(l *model.Listing) EnrichedListing {
	ticker := s.resolveTicker(l.SecurityID, l.SecurityType)
	exchangeName := ""
	if exch, err := s.exchangeRepo.GetByID(l.ExchangeID); err == nil {
		exchangeName = exch.Acronym
	}

	return EnrichedListing{
		ID:           l.ID,
		SecurityID:   l.SecurityID,
		SecurityType: l.SecurityType,
		Ticker:       ticker,
		ExchangeID:   l.ExchangeID,
		ExchangeName: exchangeName,
		Price:        l.Price,
		High:         l.High,
		Low:          l.Low,
		Change:       l.Change,
		Volume:       l.Volume,
		LastRefresh:  l.LastRefresh,
	}
}

func (s *ListingService) resolveTicker(securityID uint64, securityType string) string {
	switch securityType {
	case "stock":
		if stock, err := s.stockRepo.GetByID(securityID); err == nil {
			return stock.Ticker
		}
	case "futures":
		if fc, err := s.futuresRepo.GetByID(securityID); err == nil {
			return fc.Ticker
		}
	case "forex":
		if fp, err := s.forexRepo.GetByID(securityID); err == nil {
			return fp.Ticker
		}
	case "option":
		if opt, err := s.optionRepo.GetByID(securityID); err == nil {
			return opt.Ticker
		}
	}
	return ""
}
