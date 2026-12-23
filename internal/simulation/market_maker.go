package simulation

import (
	"math"
	"math/rand"

	"github.com/market-simulator/internal/model"
	"github.com/shopspring/decimal"
)

// MarketMakerAgent keeps a bid and an ask in the book of every listing it holds.
// It uses only limit orders.
type MarketMakerAgent struct {
	rng *rand.Rand
}

// NewMarketMakerAgent creates the archetype with its own random source.
func NewMarketMakerAgent(rng *rand.Rand) *MarketMakerAgent {
	return &MarketMakerAgent{rng: rng}
}

const (
	// reversion is how much of the distance to the fair value a market maker moves
	// its prices with each new quote.
	reversion = 0.2
	// noise is how far, as a part of the price, a market maker's opinion can differ
	// from that. It makes the price a random walk around the fair value.
	noise = 0.0005
	// tolerance is how far, as a part of half the spread, an order may be from the
	// wanted price before it is replaced.
	tolerance = 0.2
)

// Decide implements the Agent interface for the market-maker archetype.
func (a *MarketMakerAgent) Decide(view View) []AgentAction {
	var actions []AgentAction
	quotes := make(map[uint64][]model.OrderBookEntry)
	for _, o := range view.Orders {
		quotes[o.ListingID] = append(quotes[o.ListingID], o)
	}
	cash := view.Agent.AvailableCash()
	bias := WealthBias(view.Agent) // much cash: buy more, little cash: sell more

	for _, h := range view.Holdings {
		snap, ok := view.Market[h.ListingID]
		if !ok || !snap.LastPrice.IsPositive() {
			continue
		}
		middle := snap.LastPrice
		if snap.FairValue.IsPositive() {
			middle = middle.Add(snap.FairValue.Sub(middle).Mul(decimal.NewFromFloat(reversion)))
		}
		middle = middle.Mul(decimal.NewFromFloat(1 + (a.rng.Float64()*2-1)*noise*view.Speed))
		half := quoteSpread(&snap, middle, view.Speed).Div(decimal.NewFromInt(2))

		// Quantity scaled by risk tolerance, speed and wealth.
		size := float64(10+int(view.Agent.RiskTolerance.InexactFloat64()*40)) * view.Speed
		bidSize, askSize := size, size
		if bias > 0 {
			bidSize, askSize = size*(1+bias), size*(1-bias*0.5)
		} else {
			bidSize, askSize = size*(1+bias*0.5), size*(1-bias)
		}

		bid := quote{side: "bid", price: middle.Sub(half), size: max(int64(bidSize), 1)}
		ask := quote{side: "ask", price: middle.Add(half), size: max(int64(askSize), 1)}
		cancelledBids := bid.renew(quotes[h.ListingID], half, &actions)
		cancelledAsks := ask.renew(quotes[h.ListingID], half, &actions)
		units := h.AvailableQuantity()
		for _, o := range cancelledBids {
			cash = cash.Add(o.Price.Mul(decimal.NewFromInt(o.RemainingQuantity)))
		}
		for _, o := range cancelledAsks {
			units += o.RemainingQuantity
		}

		if !view.Repost && a.rng.Intn(100) < 15 {
			cash, units = a.cross(&snap, bias, cash, units, &actions)
		}
		if !bid.kept && bid.price.IsPositive() {
			if qty := min(bid.size, cash.Div(bid.price).IntPart()); qty > 0 {
				cash = cash.Sub(bid.price.Mul(decimal.NewFromInt(qty)))
				actions = append(actions, AgentAction{ListingID: h.ListingID, Direction: "bid", OrderType: "limit", Price: bid.price, Quantity: qty})
			}
		}
		if !ask.kept {
			if qty := min(ask.size, units); qty > 0 {
				actions = append(actions, AgentAction{ListingID: h.ListingID, Direction: "ask", OrderType: "limit", Price: ask.price, Quantity: qty})
			}
		}
	}
	return actions
}

// quoteSpread returns the distance between a market maker's prices: 0.3 % of the
// price, more when it swings, but between 0.1 % and 0.5 %. All of it is scaled by
// the speed of the market. Currency pairs that are traded a lot have a smaller
// spread, those that are hardly traded a larger one.
func quoteSpread(snap *ListingSnapshot, price decimal.Decimal, speed float64) decimal.Decimal {
	share := 0.003 * speed * (1 + stddev(snap.PriceTicks).Div(price).InexactFloat64())
	share = min(max(share, 0.001), 0.005*speed)
	switch snap.Liquidity {
	case "high":
		share *= 0.5
	case "low":
		share *= 2
	}
	return price.Mul(decimal.NewFromFloat(share))
}

// quote is the order that a market maker wants to have on one side.
type quote struct {
	side  string
	price decimal.Decimal
	size  int64
	kept  bool // an order that is good enough exists
}

// renew keeps one existing order that is near the wanted price and not mostly
// filled. It cancels all others on this side and returns them.
func (q *quote) renew(own []model.OrderBookEntry, half decimal.Decimal, actions *[]AgentAction) []model.OrderBookEntry {
	var cancelled []model.OrderBookEntry
	for _, o := range own {
		if o.Direction != q.side || o.Price == nil {
			continue
		}
		near := o.Price.Sub(q.price).Abs().LessThanOrEqual(half.Mul(decimal.NewFromFloat(tolerance)))
		if near && !q.kept && o.RemainingQuantity*2 >= o.Quantity {
			q.kept, q.price = true, *o.Price
			continue
		}
		*actions = append(*actions, AgentAction{ListingID: o.ListingID, Cancel: o.ID})
		cancelled = append(cancelled, o)
	}
	return cancelled
}

// cross takes a few units from the other side of the book, which keeps trades
// going in a quiet market. The limit is the best price there, so the order
// trades at once or rests at that price.
func (a *MarketMakerAgent) cross(snap *ListingSnapshot, bias float64, cash decimal.Decimal, units int64, actions *[]AgentAction) (decimal.Decimal, int64) {
	qty := int64(1 + a.rng.Intn(5))
	sellChance := 50 - int(bias*40) // 50 %, more or less by up to 40 with the wealth
	action := AgentAction{ListingID: snap.ListingID, Direction: "bid", OrderType: "limit", Price: snap.BestAsk}
	if a.rng.Intn(100) < sellChance {
		action.Direction, action.Price = "ask", snap.BestBid
	}
	if !action.Price.IsPositive() {
		return cash, units // nothing is offered
	}
	if action.Direction == "bid" {
		qty = min(qty, cash.Div(action.Price).IntPart())
	} else {
		qty = min(qty, units)
	}
	if qty <= 0 {
		return cash, units
	}
	action.Quantity = qty
	*actions = append(*actions, action)
	if action.Direction == "bid" {
		return cash.Sub(action.Price.Mul(decimal.NewFromInt(qty))), units
	}
	return cash, units - qty
}

// stddev computes the population standard deviation of a slice of decimal values.
// Returns zero if there are fewer than two data points.
func stddev(prices []decimal.Decimal) decimal.Decimal {
	n := len(prices)
	if n < 2 {
		return decimal.Zero
	}

	// Calculate mean.
	sum := decimal.Zero
	for _, p := range prices {
		sum = sum.Add(p)
	}
	mean := sum.Div(decimal.NewFromInt(int64(n)))

	// Sum of squared deviations.
	sumSq := decimal.Zero
	for _, p := range prices {
		diff := p.Sub(mean)
		sumSq = sumSq.Add(diff.Mul(diff))
	}

	variance, _ := sumSq.Div(decimal.NewFromInt(int64(n))).Float64()
	return decimal.NewFromFloat(math.Sqrt(variance))
}
