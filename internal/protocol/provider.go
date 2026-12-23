package protocol

import (
	"errors"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

	"github.com/market-simulator/internal/middleware"
	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
	"github.com/market-simulator/internal/service"
)

// This file holds what the REST and the WebSocket interface have in common, so
// that both give the same answers.

// apiError is a refused request. WebSocket clients see only code and message.
type apiError struct {
	status        int
	code, message string
}

func notFound(message string) *apiError {
	return &apiError{http.StatusNotFound, "not_found", message}
}

func invalid(message string) *apiError {
	return &apiError{http.StatusBadRequest, "validation_error", message}
}

// respond writes the result of a REST request, or its problem if there is one.
func respond(c *gin.Context, result any, problem *apiError) {
	if problem != nil {
		middleware.ApiError(c, problem.status, problem.code, problem.message)
		return
	}
	middleware.ApiSuccess(c, result)
}

// tradable returns the listing that a ticker stands for on an exchange.
func (h *ProviderHandler) tradable(exchangeID uint64, ticker string) (*model.Listing, *apiError) {
	listing, err := h.listingRepo.FindByTicker(exchangeID, ticker)
	if err != nil {
		return nil, notFound("nothing with this ticker is traded on this exchange")
	}
	return listing, nil
}

func protocolStock(stock *model.Stock, l *model.Listing) ProtocolStock {
	return ProtocolStock{
		Ticker: stock.Ticker, Name: stock.Name, Sector: stock.Sector, Price: l.Price,
		High: l.High, Low: l.Low, Volume: l.Volume, Change: l.Change,
	}
}

func (h *ProviderHandler) stockOn(exchangeID uint64, ticker string) (*ProtocolStock, *apiError) {
	listing, problem := h.tradable(exchangeID, ticker)
	if problem != nil {
		return nil, problem
	}
	if listing.SecurityType != "stock" {
		return nil, notFound("not a stock, see the listings of this exchange")
	}
	stock, err := h.stockRepo.FindByTicker(ticker)
	if err != nil {
		return nil, notFound("stock not found")
	}
	result := protocolStock(stock, listing)
	return &result, nil
}

// stocksOn returns the stocks listed on an exchange with their current prices,
// of one sector unless that is empty.
func (h *ProviderHandler) stocksOn(exchangeID uint64, sector string) ([]ProtocolStock, error) {
	listings, err := h.listingRepo.ListByExchange(exchangeID, "stock")
	if err != nil {
		return nil, err
	}
	ids := make([]uint64, len(listings))
	for i, listing := range listings {
		ids[i] = listing.SecurityID
	}
	byID, err := h.stockRepo.MapByID(ids)
	if err != nil {
		return nil, err
	}
	stocks := make([]ProtocolStock, 0, len(listings))
	for _, l := range listings {
		if stock, ok := byID[l.SecurityID]; ok && (sector == "" || stock.Sector == sector) {
			stocks = append(stocks, protocolStock(&stock, &l))
		}
	}
	return stocks, nil
}

// pageOf returns one page of a list, empty if the page lies behind its end.
func pageOf[T any](list []T, page, perPage int) []T {
	from := min((page-1)*perPage, len(list))
	return list[from:min(from+perPage, len(list))]
}

// listingsOn returns the listings of an exchange, of one security type unless
// that is empty.
func (h *ProviderHandler) listingsOn(exchangeID uint64, securityType string) ([]ProtocolListing, error) {
	listings, err := h.listingRepo.ListByExchange(exchangeID, securityType)
	if err != nil {
		return nil, err
	}
	tickers, err := h.listingRepo.Tickers(listings...)
	if err != nil {
		return nil, err
	}
	result := make([]ProtocolListing, 0, len(listings))
	for _, l := range listings {
		result = append(result, ProtocolListing{
			ListingID: l.ID, Ticker: tickers[l.ID], SecurityType: l.SecurityType,
			Price: l.Price, High: l.High, Low: l.Low, Volume: l.Volume, Change: l.Change,
		})
	}
	return result, nil
}

// tickersOf checks the tickers of a subscription and returns them the way events
// spell them. "*" stands for all.
func (h *ProviderHandler) tickersOf(exchangeID uint64, tickers []string) ([]string, *apiError) {
	listings, err := h.listingsOn(exchangeID, "")
	if err != nil {
		return nil, &apiError{http.StatusInternalServerError, "internal_error", "failed to fetch listings"}
	}
	known := map[string]bool{"*": true}
	for _, l := range listings {
		known[l.Ticker] = true
	}
	result := make([]string, 0, len(tickers))
	for _, ticker := range tickers {
		if !known[ticker] {
			ticker = repository.PairTicker(ticker)
		}
		if !known[ticker] {
			return nil, notFound("nothing with the ticker " + ticker + " is traded on this exchange")
		}
		result = append(result, ticker)
	}
	return result, nil
}

// listingOn returns a listing if it belongs to the exchange.
func (h *ProviderHandler) listingOn(exchangeID, listingID uint64) (*model.Listing, *apiError) {
	listing, err := h.listingRepo.GetByID(listingID)
	if err != nil || listing.ExchangeID != exchangeID {
		return nil, notFound("listing not found on this exchange")
	}
	return listing, nil
}

// orderBook returns up to depth price levels per side, 20 if depth is zero.
func (h *ProviderHandler) orderBook(exchangeID, listingID uint64, depth int) (*OrderBookResponse, *apiError) {
	listing, problem := h.listingOn(exchangeID, listingID)
	if problem != nil {
		return nil, problem
	}
	if depth <= 0 {
		depth = defaultOrderBookDepth
	}
	depth = min(depth, maxOrderBookDepth)
	var cached OrderBookResponse
	if h.cache.Book(listingID, depth, &cached) {
		return &cached, nil
	}
	bids, asks, err := h.obRepo.Book(listingID, depth)
	if err != nil {
		return nil, &apiError{http.StatusInternalServerError, "internal_error", "failed to fetch the order book"}
	}
	book := &OrderBookResponse{
		ListingID: listingID, Ticker: h.listingRepo.Ticker(listing), MarketPrice: listing.Price,
		Bids: make([]OrderBookLevel, 0, len(bids)), Asks: make([]OrderBookLevel, 0, len(asks)),
	}
	for _, l := range bids {
		book.Bids = append(book.Bids, OrderBookLevel(l))
	}
	for _, l := range asks {
		book.Asks = append(book.Asks, OrderBookLevel(l))
	}
	if len(bids) > 0 && len(asks) > 0 {
		book.MarketPrice = bids[0].Price.Add(asks[0].Price).Div(decimal.NewFromInt(2))
		book.Spread = asks[0].Price.Sub(bids[0].Price)
	}
	h.cache.SetBook(listingID, depth, book)
	return book, nil
}

func (h *ProviderHandler) reserve(bankID, exchangeID uint64, req ReserveRequest) (*ReserveResponse, *apiError) {
	if req.Direction != "buy" && req.Direction != "sell" {
		return nil, invalid("direction must be 'buy' or 'sell'")
	}
	if req.Quantity <= 0 {
		return nil, invalid("quantity must be positive")
	}
	listing, problem := h.tradable(exchangeID, req.Ticker)
	if problem != nil {
		return nil, problem
	}
	result, err := h.marketSvc.Reserve(bankID, listing.ID, req.Direction, req.Quantity)
	if errors.Is(err, service.ErrInsufficientLiquidity) {
		return nil, &apiError{http.StatusConflict, "insufficient_quantity", err.Error()}
	}
	if errors.Is(err, service.ErrInvalidOrder) {
		return nil, invalid(err.Error())
	}
	if err != nil {
		return nil, &apiError{http.StatusBadRequest, "reserve_failed", err.Error()}
	}
	matches := make([]ReserveMatch, 0, len(result.Matches))
	for _, m := range result.Matches {
		matches = append(matches, ReserveMatch{Price: m.Price, Quantity: m.Quantity})
	}
	return &ReserveResponse{
		ReservationID:   result.ReservationID,
		Direction:       result.Direction,
		Ticker:          h.listingRepo.Ticker(listing),
		ListingID:       listing.ID,
		Quantity:        result.TotalQuantity,
		Price:           result.TotalPrice.DivRound(decimal.NewFromInt(result.TotalQuantity), 8),
		TotalCost:       result.TotalPrice,
		ExpiresAt:       result.ExpiresAt,
		Matches:         matches,
		SecuritiesDelta: result.SecuritiesDelta, CostDelta: result.CostDelta,
	}, nil
}

// reservation describes a reservation of a bank and its settlement.
func (h *ProviderHandler) reservation(bankID, reservationID uint64) (*ReservationResponse, *apiError) {
	res, matches, err := h.marketSvc.GetReservation(bankID, reservationID)
	if err != nil {
		return nil, notFound(err.Error())
	}
	answer := &ReservationResponse{Reservation: *res, Matches: make([]ReservationMatchResponse, 0, len(matches))}
	for _, m := range matches {
		answer.Matches = append(answer.Matches, ReservationMatchResponse{EntryID: m.OrderBookEntryID, Price: m.Price, Quantity: m.Quantity})
	}
	if listing, err := h.listingRepo.GetByID(res.ListingID); err == nil {
		answer.Ticker = h.listingRepo.Ticker(listing)
		answer.ExchangeName = h.resolveExchangeName(listing.ExchangeID)
	}
	if states := h.settlements.States(bankID, SettlementReference{ReservationID: &res.ID}); len(states) > 0 {
		answer.Settlement = &states[0]
	}
	return answer, nil
}

func (h *ProviderHandler) confirm(bankID, reservationID uint64, callbackURL string) (any, *apiError) {
	err := h.settlements.Start(bankID, reservationID, callbackURL)
	if errors.Is(err, service.ErrReservationExpired) {
		return nil, &apiError{http.StatusGone, "reservation_expired", err.Error()}
	}
	if err != nil {
		return nil, &apiError{http.StatusBadRequest, "confirm_failed", err.Error()}
	}
	return gin.H{"status": "confirmed", "settlement": "in_progress"}, nil
}

// receivePayment takes a client's payment for stock it bought, or its answer to a
// reversal of a sale.
func (h *ProviderHandler) receivePayment(bankID uint64, req *ReceivePaymentRequest) (*SettlementResponse, *apiError) {
	switch req.Type {
	case MessagePayment:
		return settlementAnswer(h.settlements.RecordPayment(bankID, req), "payment_rejected")
	case MessageReversal:
		h.settlements.ReversalReceived(bankID, req.SettlementReference)
		return settlementAnswer(nil, "")
	}
	return nil, invalid("type must be 'payment' or 'reversal'")
}

// receiveStock takes the stock that a client sells, or its answer to a reversal
// of a purchase.
func (h *ProviderHandler) receiveStock(bankID uint64, req *ReceiveStockRequest) (*SettlementResponse, *apiError) {
	switch req.Type {
	case MessageDelivery:
		return settlementAnswer(h.settlements.RecordStock(bankID, req), "delivery_rejected")
	case MessageReversal:
		h.settlements.ReversalReceived(bankID, req.SettlementReference)
		return settlementAnswer(nil, "")
	}
	return nil, invalid("type must be 'delivery' or 'reversal'")
}

func settlementAnswer(err error, refused string) (*SettlementResponse, *apiError) {
	if errors.Is(err, ErrSettlementFailed) || errors.Is(err, repository.ErrSettlementEnded) {
		return nil, &apiError{http.StatusBadGateway, "settlement_failed", err.Error()}
	}
	if err != nil {
		return nil, &apiError{http.StatusBadRequest, refused, err.Error()}
	}
	return &SettlementResponse{Status: "accepted"}, nil
}

// placeOrder also reports whether the order existed already, because the bank sent
// it again with the same reference.
func (h *ProviderHandler) placeOrder(bankID, exchangeID uint64, req OrderRequest) (order *OrderResponse, repeated bool, problem *apiError) {
	if req.CallbackURL != "" && !IsHTTPURL(req.CallbackURL) {
		return nil, false, invalid("callback_url must be an http or https address")
	}
	listing, problem := h.tradable(exchangeID, req.Ticker)
	if problem != nil {
		// The contract may have expired since the bank placed this order.
		if req.ClientReference != "" {
			known, _, _ := h.orders(bankID, exchangeID, repository.BankOrderFilters{ClientReference: req.ClientReference}, 1, 1)
			if len(known) == 1 && known[0].Ticker == req.Ticker && known[0].Direction == req.Direction && known[0].Quantity == req.Quantity {
				return known[0], true, nil
			}
		}
		return nil, false, problem
	}
	result, repeated, err := h.marketSvc.PlaceOrder(bankID, service.PlaceOrderRequest{
		ListingID: listing.ID, Direction: req.Direction, OrderType: req.OrderType, Quantity: req.Quantity,
		LimitValue: req.LimitValue, StopValue: req.StopValue, AllOrNone: req.AllOrNone, CallbackURL: req.CallbackURL, ClientReference: req.ClientReference,
	})
	switch {
	case errors.Is(err, service.ErrInvalidOrder):
		return nil, false, invalid(err.Error())
	case errors.Is(err, service.ErrReferenceConflict):
		return nil, false, &apiError{http.StatusConflict, "reference_conflict", err.Error()}
	case errors.Is(err, service.ErrContractExpired):
		return nil, false, &apiError{http.StatusBadRequest, "order_failed", err.Error()}
	case err != nil:
		log.Printf("WARN: order of bank %d: %v", bankID, err)
		return nil, false, &apiError{http.StatusInternalServerError, "internal_error", "the order could not be placed"}
	}
	return h.orderResponse(bankID, result), repeated, nil
}

// orders returns a page of a bank's orders and how many there are.
func (h *ProviderHandler) orders(bankID, exchangeID uint64, filters repository.BankOrderFilters, page, perPage int) ([]*OrderResponse, int64, *apiError) {
	list, total, err := h.marketSvc.ListOrders(bankID, exchangeID, filters, page, perPage)
	if errors.Is(err, service.ErrInvalidOrder) {
		return nil, 0, invalid(err.Error())
	}
	if err != nil {
		return nil, 0, &apiError{http.StatusInternalServerError, "internal_error", "failed to fetch orders"}
	}
	orders := make([]*OrderResponse, 0, len(list))
	for i := range list {
		orders = append(orders, h.orderResponse(bankID, &list[i]))
	}
	return orders, total, nil
}

func (h *ProviderHandler) order(bankID, orderID uint64) (*OrderResponse, *apiError) {
	result, err := h.marketSvc.GetOrder(bankID, orderID)
	if err != nil {
		return nil, notFound(err.Error())
	}
	return h.orderResponse(bankID, result), nil
}

func (h *ProviderHandler) cancelOrder(bankID, orderID uint64) (*CancelOrderResponse, *apiError) {
	if err := h.marketSvc.CancelOrder(bankID, orderID); err != nil {
		return nil, &apiError{http.StatusBadRequest, "cancel_failed", err.Error()}
	}
	order, problem := h.order(bankID, orderID)
	if problem != nil {
		return nil, problem
	}
	return &CancelOrderResponse{
		Status: order.Status, FilledQuantity: order.FilledQuantity, RemainingCancelled: order.RemainingQuantity,
	}, nil
}

func (h *ProviderHandler) orderResponse(bankID uint64, o *service.BankOrderResult) *OrderResponse {
	fills := make([]OrderFill, 0, len(o.Fills))
	for _, f := range o.Fills {
		fills = append(fills, OrderFill{Price: f.Price, Quantity: f.Quantity, TotalCost: f.TotalCost, FilledAt: f.FilledAt})
	}
	answer := &OrderResponse{
		OrderID: o.OrderID, ClientReference: o.ClientReference, Status: o.Status, Direction: o.Direction, OrderType: o.OrderType,
		Ticker: o.Ticker, ListingID: o.ListingID, Quantity: o.Quantity, FilledQuantity: o.FilledQuantity,
		RemainingQuantity: o.RemainingQuantity, LimitValue: o.LimitValue, StopValue: o.StopValue,
		Fills: fills, TotalFilledCost: o.TotalFilledCost, SecuritiesDelta: o.SecuritiesDelta, CostDelta: o.CostDelta,
	}
	if o.Settles {
		answer.Settlements = h.settlements.States(bankID, SettlementReference{OrderID: &o.OrderID})
	}
	return answer
}
