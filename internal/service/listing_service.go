package service

import (
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
)

type ListingService struct {
	listingRepo *repository.ListingRepository
}

func NewListingService(listingRepo *repository.ListingRepository) *ListingService {
	return &ListingService{listingRepo: listingRepo}
}

func (s *ListingService) ListListings(page, perPage int, filters repository.ListingFilters) ([]model.Listing, int64, error) {
	return s.listingRepo.ListPaginated(page, perPage, filters)
}

func (s *ListingService) GetByID(id uint64) (*model.Listing, error) {
	return s.listingRepo.GetByID(id)
}

func (s *ListingService) GetDailyPrices(listingID uint64, days int) ([]model.ListingDailyPrice, error) {
	return s.listingRepo.GetDailyPrices(listingID, days)
}
