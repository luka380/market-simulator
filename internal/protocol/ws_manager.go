package protocol

import (
	"encoding/json"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// writeTimeout is how long sending one message may take.
const writeTimeout = 10 * time.Second

// WSConnection represents a single authenticated WebSocket connection.
type WSConnection struct {
	conn          *websocket.Conn
	bankID        uint64
	exchangeID    uint64
	authenticated bool
	subscriptions map[string]map[string]bool // channel → set of tickers ("*" = all)
	sendCh        chan []byte
	closed        bool       // guarded by mu
	mu            sync.Mutex // guards subscriptions, closed and sends on sendCh
}

// NewWSConnection creates a tracked WebSocket connection.
func NewWSConnection(conn *websocket.Conn, exchangeID uint64) *WSConnection {
	return &WSConnection{
		conn:          conn,
		exchangeID:    exchangeID,
		subscriptions: make(map[string]map[string]bool),
		sendCh:        make(chan []byte, 256),
	}
}

// Send queues a message for sending to the client. Messages for a connection
// that has been closed are dropped. It reports whether the message was queued.
func (c *WSConnection) Send(msg []byte) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	select {
	case c.sendCh <- msg:
		return true
	default:
		log.Printf("WARN: ws send buffer full for bank %d, dropping message", c.bankID)
		return false
	}
}

// WritePump reads from sendCh and writes to the WebSocket.
// Run as a goroutine per connection.
func (c *WSConnection) WritePump() {
	defer c.conn.Close()
	for msg := range c.sendCh {
		// A client that stops reading must not hold this goroutine forever.
		_ = c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
			log.Printf("WARN: ws write error for bank %d: %v", c.bankID, err)
			return
		}
	}
	_ = c.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(writeTimeout))
}

// IsSubscribed checks if this connection wants a given event for a given ticker.
func (c *WSConnection) IsSubscribed(channel, ticker string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	tickers, ok := c.subscriptions[channel]
	if !ok {
		return false
	}
	return tickers["*"] || tickers[ticker]
}

func (c *WSConnection) subscribedTo(channel string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.subscriptions[channel]) > 0
}

// Subscribe adds subscriptions for the given channels and tickers.
func (c *WSConnection) Subscribe(channels []string, tickers []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, ch := range channels {
		if c.subscriptions[ch] == nil {
			c.subscriptions[ch] = make(map[string]bool)
		}
		for _, t := range tickers {
			c.subscriptions[ch][t] = true
		}
	}
}

// Unsubscribe removes subscriptions for the given channels and tickers.
func (c *WSConnection) Unsubscribe(channels []string, tickers []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, ch := range channels {
		if c.subscriptions[ch] == nil {
			continue
		}
		for _, t := range tickers {
			delete(c.subscriptions[ch], t)
		}
		if len(c.subscriptions[ch]) == 0 {
			delete(c.subscriptions, ch)
		}
	}
}

func (c *WSConnection) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// Close stops the write pump, once it has sent what is queued, and that
// closes the socket. It is safe to call twice and while other goroutines are sending.
func (c *WSConnection) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	close(c.sendCh)
}

// --- WSManager ---

// WSEvent is a server-pushed event to broadcast to connected clients.
type WSEvent struct {
	Event string      `json:"event"`
	Data  interface{} `json:"data"`
}

// WSManager tracks all active WebSocket connections and broadcasts events.
type WSManager struct {
	mu          sync.RWMutex
	connections map[*WSConnection]bool
	byBankID    map[uint64][]*WSConnection
	byExchange  map[uint64][]*WSConnection
}

// NewWSManager creates a new WebSocket connection manager.
func NewWSManager() *WSManager {
	return &WSManager{
		connections: make(map[*WSConnection]bool),
		byBankID:    make(map[uint64][]*WSConnection),
		byExchange:  make(map[uint64][]*WSConnection),
	}
}

// Register adds a connection to the manager.
func (m *WSManager) Register(conn *WSConnection) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.connections[conn] {
		return
	}
	m.connections[conn] = true
	m.byBankID[conn.bankID] = append(m.byBankID[conn.bankID], conn)
	m.byExchange[conn.exchangeID] = append(m.byExchange[conn.exchangeID], conn)
}

// Unregister removes a connection from the manager.
func (m *WSManager) Unregister(conn *WSConnection) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.connections, conn)

	// Remove from byBankID
	bankConns := m.byBankID[conn.bankID]
	for i, c := range bankConns {
		if c == conn {
			m.byBankID[conn.bankID] = append(bankConns[:i], bankConns[i+1:]...)
			break
		}
	}
	if len(m.byBankID[conn.bankID]) == 0 {
		delete(m.byBankID, conn.bankID)
	}

	// Remove from byExchange
	exchConns := m.byExchange[conn.exchangeID]
	for i, c := range exchConns {
		if c == conn {
			m.byExchange[conn.exchangeID] = append(exchConns[:i], exchConns[i+1:]...)
			break
		}
	}
	if len(m.byExchange[conn.exchangeID]) == 0 {
		delete(m.byExchange, conn.exchangeID)
	}
}

// BroadcastToExchange sends an event to all connections on a specific exchange
// that are subscribed to the event's channel and ticker.
func (m *WSManager) BroadcastToExchange(exchangeID uint64, event WSEvent, ticker string) {
	m.mu.RLock()
	conns := slices.Clone(m.byExchange[exchangeID])
	m.mu.RUnlock()

	msg, err := json.Marshal(event)
	if err != nil {
		return
	}

	for _, conn := range conns {
		if conn.IsSubscribed(event.Event, ticker) {
			conn.Send(msg)
		}
	}
}

// SendToBank sends an event to all connections for a specific bank
// (for order fills, settlement events — no subscription check needed). It
// reports whether at least one connection took it.
func (m *WSManager) SendToBank(bankID uint64, event WSEvent) (sent bool) {
	m.mu.RLock()
	conns := slices.Clone(m.byBankID[bankID])
	m.mu.RUnlock()

	if len(conns) == 0 {
		return false
	}
	msg, err := json.Marshal(event)
	if err != nil {
		return false
	}

	for _, conn := range conns {
		if conn.Send(msg) {
			sent = true
		}
	}
	return sent
}

// HasSubscribers reports whether any client subscribed to a channel.
func (m *WSManager) HasSubscribers(channel string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for conn := range m.connections {
		if conn.subscribedTo(channel) {
			return true
		}
	}
	return false
}

// HasConnections reports whether any client is connected.
func (m *WSManager) HasConnections() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.connections) > 0
}
