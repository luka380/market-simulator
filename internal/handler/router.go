package handler

import "github.com/gin-gonic/gin"

func SetupRouter(
	bankHandler *BankHandler,
	exchangeHandler *ExchangeHandler,
	securityHandler *SecurityHandler,
	listingHandler *ListingHandler,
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
		}
	}

	return r
}
