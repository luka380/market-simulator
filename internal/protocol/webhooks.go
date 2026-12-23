package protocol

import (
	"log"
	"net/http"
	"sync"

	"github.com/market-simulator/internal/repository"
)

// maxQueuedWebhooks limits the calls that wait for one slow bank.
const maxQueuedWebhooks = 1000

// Webhooks tells banks about the fills of their orders at the callback_url of
// the order. Trading does not wait for the calls. Those of one bank are made one
// after another, in the order of the fills, and a slow bank delays no other. A
// call that fails is not repeated: the order itself always shows the truth.
type Webhooks struct {
	httpClient   *http.Client
	externalRepo *repository.ExternalExchangeRepository

	mu     sync.Mutex
	queues map[uint64][]webhookCall // by bank; present while a goroutine works on it
}

type webhookCall struct {
	url  string
	fill OrderFillWebhook
}

// NewWebhooks needs the HTTP client from NewHTTPClient, because banks choose
// the addresses.
func NewWebhooks(httpClient *http.Client, externalRepo *repository.ExternalExchangeRepository) *Webhooks {
	return &Webhooks{httpClient: httpClient, externalRepo: externalRepo, queues: make(map[uint64][]webhookCall)}
}

// Send queues one call and returns at once.
func (w *Webhooks) Send(bankID uint64, url string, fill OrderFillWebhook) {
	w.mu.Lock()
	defer w.mu.Unlock()
	queue, working := w.queues[bankID]
	if len(queue) >= maxQueuedWebhooks {
		log.Printf("WARN: webhook: queue of bank %d is full, fill of order %d dropped", bankID, fill.OrderID)
		return
	}
	w.queues[bankID] = append(queue, webhookCall{url, fill})
	if !working {
		go w.work(bankID)
	}
}

// work makes the calls of one bank until none is left.
func (w *Webhooks) work(bankID uint64) {
	for {
		w.mu.Lock()
		queue := w.queues[bankID]
		if len(queue) == 0 {
			delete(w.queues, bankID)
			w.mu.Unlock()
			return
		}
		call := queue[0]
		w.queues[bankID] = queue[1:]
		w.mu.Unlock()

		client := NewClient(w.httpClient, call.url, keyFor(w.externalRepo, bankID))
		if err := client.SendFillWebhook(call.fill); err != nil {
			log.Printf("WARN: webhook: fill of order %d not delivered: %v", call.fill.OrderID, err)
		}
	}
}

// keyFor returns the key that a bank received when it registered an exchange of
// its own, or "" if it has none.
func keyFor(repo *repository.ExternalExchangeRepository, bankID uint64) string {
	if ext, err := repo.FindByBankID(bankID); err == nil {
		return ext.ProtocolKey
	}
	return ""
}
