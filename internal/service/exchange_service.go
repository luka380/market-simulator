package service

import (
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
)

type ExchangeService struct {
	repo        *repository.ExchangeRepository
	listingRepo *repository.ListingRepository
}

func NewExchangeService(repo *repository.ExchangeRepository, listingRepo *repository.ListingRepository) *ExchangeService {
	return &ExchangeService{repo: repo, listingRepo: listingRepo}
}

func (s *ExchangeService) ListAll() ([]model.StockExchange, error) {
	return s.repo.ListAll()
}

func (s *ExchangeService) GetByID(id uint64) (*model.StockExchange, error) {
	return s.repo.GetByID(id)
}

func (s *ExchangeService) ListListingsByExchange(exchangeID uint64, securityType string, page, perPage int) ([]model.Listing, int64, error) {
	filters := repository.ListingFilters{
		ExchangeID:   exchangeID,
		SecurityType: securityType,
	}
	return s.listingRepo.ListPaginated(page, perPage, filters)
}
