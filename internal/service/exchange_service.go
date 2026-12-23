package service

import (
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
)

type ExchangeService struct {
	repo *repository.ExchangeRepository
}

func NewExchangeService(repo *repository.ExchangeRepository) *ExchangeService {
	return &ExchangeService{repo: repo}
}

func (s *ExchangeService) List(filters repository.ExchangeFilters) ([]model.StockExchange, error) {
	return s.repo.List(filters)
}

func (s *ExchangeService) GetByID(id uint64) (*model.StockExchange, error) {
	return s.repo.GetByID(id)
}
