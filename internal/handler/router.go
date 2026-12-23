package handler

import (
	"github.com/gin-gonic/gin"

	"github.com/market-simulator/internal/external"
	"github.com/market-simulator/internal/middleware"
	"github.com/market-simulator/internal/protocol"
)

// maxBodyBytes is far above any request of this API.
const maxBodyBytes = 1 << 20

func SetupRouter(
	bankHandler *BankHandler,
	exchangeHandler *ExchangeHandler,
	securityHandler *SecurityHandler,
	listingHandler *ListingHandler,
	historyHandler *HistoryHandler,
	adminHandler *AdminHandler,
	registryHandler *ExchangeRegistryHandler,
	protocolProvider *protocol.ProviderHandler,
	externalHandler *external.Handler,
	wsHandler *protocol.WSHandler,
	authMiddleware gin.HandlerFunc,
	adminMiddleware gin.HandlerFunc,
	limiter *middleware.RateLimiter,
) *gin.Engine {
	r := gin.Default()
	// Without this, anyone could choose the address they are limited by with an
	// X-Forwarded-For header.
	_ = r.SetTrustedProxies(nil)
	// The ticker EUR/USD arrives as EUR%2FUSD and must stay one part of the path.
	r.UseRawPath = true
	r.Use(middleware.BodyLimit(maxBodyBytes), middleware.StorableText())

	// Authenticated and limited per bank
	api := r.Group("/api", authMiddleware)
	{
		// Bank info
		api.GET("/banks/me", bankHandler.Me)

		// Data API - Market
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
		}

		// Protocol discovery & registration
		api.GET("/exchanges", registryHandler.DiscoverExchanges)
		api.POST("/exchanges/register-external", registryHandler.RegisterExternal)
		api.DELETE("/exchanges/external/:id", registryHandler.DeactivateExternal)
	}

	// Everything below without a bank key is limited per address. For the admin
	// routes the limit comes first, so that the key cannot be guessed quickly.
	perIP := limiter.PerIP()

	// Admin - needs the operator's key, a bank key is not enough
	r.POST("/api/banks/register", perIP, adminMiddleware, bankHandler.Register)
	admin := r.Group("/api/admin", perIP, adminMiddleware)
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
		admin.POST("/exchanges/add-external", registryHandler.AdminAddExternal)
		admin.DELETE("/exchanges/external/:id", registryHandler.AdminDeactivateExternal)
	}

	// Protocol API (per exchange) - authenticated
	proto := r.Group("/exchanges/:exchange_id/protocol", authMiddleware)
	{
		// Market data
		proto.GET("/stocks", protocolProvider.ListStocks)
		proto.GET("/stocks/:ticker", protocolProvider.GetStock)
		proto.GET("/listings", protocolProvider.ListListings)
		proto.GET("/listings/:listing_id/orderbook", protocolProvider.GetOrderBook)
		proto.GET("/listings/:listing_id/history", protocolProvider.GetHistory)

		// Trading - reserve
		proto.POST("/reserve", protocolProvider.Reserve)
		proto.GET("/reserve/:id", protocolProvider.GetReservation)
		proto.POST("/reserve/:id/confirm", protocolProvider.ConfirmReservation)
		proto.POST("/reserve/:id/cancel", protocolProvider.CancelReservation)

		// Trading - orders
		proto.POST("/orders", protocolProvider.PlaceOrder)
		proto.GET("/orders", protocolProvider.ListOrders)
		proto.GET("/orders/:id", protocolProvider.GetOrder)
		proto.DELETE("/orders/:id", protocolProvider.CancelOrder)

		// Settlement
		proto.POST("/receive-payment", protocolProvider.ReceivePayment)
		proto.POST("/receive-stock", protocolProvider.ReceiveStock)
	}

	// WebSocket clients authenticate with their first message, not with a header
	r.GET("/exchanges/:exchange_id/protocol/ws", perIP, wsHandler.HandleUpgrade)

	// Exchanges on which the agents trade call these. The token proves who calls.
	callbacks := r.Group("/protocol/:token", perIP)
	{
		callbacks.POST("/receive-stock", externalHandler.ReceiveStock)
		callbacks.POST("/receive-payment", externalHandler.ReceivePayment)
		callbacks.POST("/webhook/order-fill", externalHandler.WebhookOrderFill)
	}

	return r
}
