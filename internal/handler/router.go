package handler

import "github.com/gin-gonic/gin"

func SetupRouter(
	bankHandler *BankHandler,
	exchangeHandler *ExchangeHandler,
	securityHandler *SecurityHandler,
	listingHandler *ListingHandler,
	marketHandler *MarketHandler,
	historyHandler *HistoryHandler,
	adminHandler *AdminHandler,
	authMiddleware gin.HandlerFunc,
) *gin.Engine {
	r := gin.Default()

	// Public
	r.POST("/api/banks/register", bankHandler.Register)

	// Authenticated
	api := r.Group("/api", authMiddleware)
	{
		api.GET("/banks/me", bankHandler.Me)

		mkt := api.Group("/market")
		{
			mkt.GET("/exchanges", exchangeHandler.List)
			mkt.GET("/exchanges/:id", exchangeHandler.GetByID)
			mkt.GET("/exchanges/:id/listings", exchangeHandler.ListListings)

			mkt.GET("/stocks", securityHandler.ListStocks)
			mkt.GET("/stocks/:ticker", securityHandler.GetStock)
			mkt.GET("/stocks/:ticker/listings", securityHandler.GetStockListings)

			mkt.GET("/futures", securityHandler.ListFutures)
			mkt.GET("/futures/:ticker", securityHandler.GetFutures)

			mkt.GET("/forex", securityHandler.ListForex)
			mkt.GET("/forex/:ticker", securityHandler.GetForex)

			mkt.GET("/options", securityHandler.ListOptions)
			mkt.GET("/options/:ticker", securityHandler.GetOption)

			mkt.GET("/listings", listingHandler.List)
			mkt.GET("/listings/:id", listingHandler.GetByID)
			mkt.GET("/listings/:id/daily", listingHandler.GetDailyPrices)
			mkt.GET("/listings/:id/history", historyHandler.GetHistory)

			// Trading (reserve/confirm/cancel)
			mkt.POST("/reserve", marketHandler.Reserve)
			mkt.POST("/reserve/:id/confirm", marketHandler.ConfirmReservation)
			mkt.POST("/reserve/:id/cancel", marketHandler.CancelReservation)
			mkt.GET("/reserve/:id", marketHandler.GetReservation)

			// Order management
			mkt.POST("/orders", marketHandler.PlaceOrder)
			mkt.GET("/orders", marketHandler.ListOrders)
			mkt.GET("/orders/:id", marketHandler.GetOrder)
			mkt.DELETE("/orders/:id", marketHandler.CancelOrder)
		}

		// Admin
		admin := api.Group("/admin")
		{
			admin.POST("/exchanges/toggle-hours", adminHandler.ToggleHours)
			admin.POST("/simulation/speed", adminHandler.SetSpeed)
			admin.GET("/agents", adminHandler.ListAgents)
			admin.GET("/stats", adminHandler.GetStats)
			admin.GET("/fast-mode", adminHandler.GetFastMode)
			admin.POST("/fast-mode", adminHandler.SetFastMode)
			admin.GET("/agent-external-trading", adminHandler.GetExternalTrading)
			admin.POST("/agent-external-trading", adminHandler.SetExternalTrading)
			admin.GET("/conservation-check", adminHandler.CheckConservation)
		}
	}

	return r
}
