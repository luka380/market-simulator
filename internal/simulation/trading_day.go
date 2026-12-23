package simulation

import (
	"cmp"
	"errors"
	"log"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
)

// Settings that let a restarted market continue on the same day.
const (
	settingTradingDay = "trading_day"
	// SettingMarketTime is where the clock stood, for clock.Resume.
	SettingMarketTime = "market_time"
)

// keepTime stores the market time and ends the trading day when a new one has
// begun. Trading days follow the market clock and change at midnight UTC.
func (s *SimulationLoop) keepTime(now time.Time) error {
	if err := s.settingRepo.Set(SettingMarketTime, now.UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	today := now.UTC().Truncate(24 * time.Hour)
	text, err := s.settingRepo.Get(settingTradingDay)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return s.settingRepo.Set(settingTradingDay, today.Format(time.DateOnly)) // the market's first day
	}
	if err != nil {
		return err
	}
	day, err := time.Parse(time.DateOnly, text)
	if err != nil {
		return err
	}
	if !day.Before(today) {
		return nil
	}
	return s.closeDay(day, today)
}

// closeDay records the prices and volumes of the day that ended and starts the
// next one, for which every listing begins at its last price with no volume.
// Everything happens in one transaction: a restart cannot count a day twice.
func (s *SimulationLoop) closeDay(day, next time.Time) error {
	var recorded int64
	err := s.db.Transaction(func(tx *gorm.DB) error {
		// The lock makes trades wait, so none falls between the two days.
		var listings []model.Listing
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("expired_at IS NULL").Order("id").Find(&listings).Error; err != nil {
			return err
		}
		prices := make([]model.ListingDailyPrice, 0, len(listings))
		for _, l := range listings {
			open := l.Open
			if open.IsZero() { // no trade yet since the listing was created
				open = l.Price
			}
			prices = append(prices, model.ListingDailyPrice{
				ListingID: l.ID, Date: day, Open: open, High: l.High, Low: l.Low, Close: l.Price, Volume: l.Volume,
			})
		}
		var err error
		if recorded, err = repository.NewListingDailyPriceRepository(tx).CreateMissing(prices); err != nil {
			return err
		}
		if err := tx.Model(&model.Listing{}).Where("expired_at IS NULL").UpdateColumns(map[string]any{
			"open": gorm.Expr("price"), "high": gorm.Expr("price"), "low": gorm.Expr("price"),
			"previous_close": gorm.Expr("price"), "change": 0, "volume": 0, "version": gorm.Expr("version + 1"),
		}).Error; err != nil {
			return err
		}
		if err := classifyPairs(tx, listings); err != nil {
			return err
		}
		return repository.NewSystemSettingRepository(tx).Set(settingTradingDay, next.Format(time.DateOnly))
	})
	if err == nil {
		s.securities.Forex = nil // load the new classes
		log.Printf("trading day %s ended: recorded %d listings, volumes start again at zero", day.Format(time.DateOnly), recorded)
	}
	return err
}

// classifyPairs sets the liquidity of the currency pairs by the volumes of the
// day that ended. The busiest seventh is "high" and the quietest quarter "low",
// which are the shares they start with. Without any trade nothing changes.
func classifyPairs(tx *gorm.DB, listings []model.Listing) error {
	pairs := slices.DeleteFunc(slices.Clone(listings), func(l model.Listing) bool { return l.SecurityType != "forex" })
	slices.SortStableFunc(pairs, func(a, b model.Listing) int { return cmp.Compare(b.Volume, a.Volume) })
	if len(pairs) == 0 || pairs[0].Volume == 0 {
		return nil
	}
	for i, l := range pairs {
		class := "medium"
		if i < len(pairs)/7 {
			class = "high"
		} else if i >= len(pairs)-len(pairs)/4 {
			class = "low"
		}
		if err := tx.Model(&model.ForexPair{}).Where("id = ?", l.SecurityID).Update("liquidity", class).Error; err != nil {
			return err
		}
	}
	return nil
}
