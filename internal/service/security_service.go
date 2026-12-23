package service

import (
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
)

type SecurityService struct {
	stockRepo   *repository.StockRepository
	futuresRepo *repository.FuturesRepository
	forexRepo   *repository.ForexRepository
	optionRepo  *repository.OptionRepository
	listingRepo *repository.ListingRepository
}

func NewSecurityService(
	stockRepo *repository.StockRepository,
	futuresRepo *repository.FuturesRepository,
	forexRepo *repository.ForexRepository,
	optionRepo *repository.OptionRepository,
	listingRepo *repository.ListingRepository,
) *SecurityService {
	return &SecurityService{
		stockRepo:   stockRepo,
		futuresRepo: futuresRepo,
		forexRepo:   forexRepo,
		optionRepo:  optionRepo,
		listingRepo: listingRepo,
	}
}

func (s *SecurityService) ListStocks(page, perPage int, filters repository.StockFilters) ([]model.Stock, int64, error) {
	return s.stockRepo.ListPaginated(page, perPage, filters)
}

func (s *SecurityService) GetStock(ticker string) (*model.Stock, error) {
	return s.stockRepo.FindByTicker(ticker)
}

func (s *SecurityService) GetStockListings(ticker string) ([]model.Listing, error) {
	stock, err := s.stockRepo.FindByTicker(ticker)
	if err != nil {
		return nil, err
	}
	return s.listingRepo.ListBySecurityID(stock.ID, "stock")
}

func (s *SecurityService) ListFutures(page, perPage int, filters repository.FuturesFilters) ([]model.FuturesContract, int64, error) {
	return s.futuresRepo.ListPaginated(page, perPage, filters)
}

func (s *SecurityService) GetFutures(ticker string) (*model.FuturesContract, error) {
	return s.futuresRepo.FindByTicker(ticker)
}

func (s *SecurityService) ListForex(filters repository.ForexFilters) ([]model.ForexPair, error) {
	return s.forexRepo.List(filters)
}

func (s *SecurityService) GetForex(ticker string) (*model.ForexPair, error) {
	return s.forexRepo.FindByTicker(ticker)
}

func (s *SecurityService) ListOptions(page, perPage int, filters repository.OptionFilters) ([]model.Option, int64, error) {
	return s.optionRepo.ListPaginated(page, perPage, filters)
}

func (s *SecurityService) GetOption(ticker string) (*model.Option, error) {
	return s.optionRepo.FindByTicker(ticker)
}
