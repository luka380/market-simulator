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

func (s *SecurityService) ListFutures(page, perPage int) ([]model.FuturesContract, int64, error) {
	return s.futuresRepo.ListPaginated(page, perPage)
}

func (s *SecurityService) GetFutures(ticker string) (*model.FuturesContract, error) {
	return s.futuresRepo.FindByTicker(ticker)
}

func (s *SecurityService) ListForex() ([]model.ForexPair, error) {
	return s.forexRepo.ListAll()
}

func (s *SecurityService) GetForex(ticker string) (*model.ForexPair, error) {
	return s.forexRepo.FindByTicker(ticker)
}

func (s *SecurityService) ListOptions(page, perPage int, stockID uint64) ([]model.Option, int64, error) {
	return s.optionRepo.ListPaginated(page, perPage, stockID)
}

func (s *SecurityService) GetOption(ticker string) (*model.Option, error) {
	return s.optionRepo.FindByTicker(ticker)
}
