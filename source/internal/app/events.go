package app

import (
	"fmt"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/events"
	"example.edu/6cc545/cw1/internal/httpapi"
	"example.edu/6cc545/cw1/internal/model"
	"example.edu/6cc545/cw1/internal/storage"
)

const eventQueueSize = 16

// eventStats is what GET /v1/events/stats returns.
type eventStats struct {
	Published       int `json:"published"`
	Delivered       int `json:"delivered"`
	Dropped         int `json:"dropped"`
	PublishErrors   int `json:"publish_errors"`
	CounterReceived int `json:"counter_received"`

	ForwardSent       int `json:"forward_sent"`       // HTTP deliveries a peer accepted
	ForwardFailed     int `json:"forward_failed"`     // HTTP tries that failed
	ForwardDropped    int `json:"forward_dropped"`    // events given up after every try
	InboundAccepted   int `json:"inbound_accepted"`   // new events received from peers
	InboundDuplicates int `json:"inbound_duplicates"` // repeats received and ignored
}

// eventCounts is shared by the publish hook, the counter consumer and the
// stats handler, so every access goes through mu.
type eventCounts struct {
	mu sync.Mutex
	s  eventStats
}

func (c *eventCounts) recordPublish(d events.Delivery, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.s.PublishErrors++
		return
	}
	c.s.Published++
	c.s.Delivered += d.Delivered
	c.s.Dropped += d.Dropped
}

func (c *eventCounts) recordReceived() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.s.CounterReceived++
}

func (c *eventCounts) recordForwardTry(ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ok {
		c.s.ForwardSent++
		return
	}
	c.s.ForwardFailed++
}

func (c *eventCounts) recordForwardDropped() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.s.ForwardDropped++
}

func (c *eventCounts) recordInbound(duplicate bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if duplicate {
		c.s.InboundDuplicates++
		return
	}
	c.s.InboundAccepted++
}

func (c *eventCounts) snapshot() eventStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.s
}

// wireEvents creates the node's one bus, starts its consumers and returns
// the bus, the shared counts, the hook POST /v1/files calls after a successful
// insert, the publisher for Week 10's local-only synchronisation completion
// events, and a stop function that closes the bus and waits for the consumers.
func wireEvents(c config.Config, mux *http.ServeMux) (*events.Bus, *eventCounts, func(model.FileMetadata), func(storage.Metadata), func(), error) {
	bus, err := events.New(eventQueueSize)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	counter, err := bus.Subscribe(events.KindFileAdded)
	if err != nil {
		_ = bus.Close()
		return nil, nil, nil, nil, nil, err
	}
	logger, err := bus.Subscribe(events.KindFileAdded)
	if err != nil {
		_ = bus.Close()
		return nil, nil, nil, nil, nil, err
	}
	peerLogger, err := bus.Subscribe(events.KindPeerFileAdded)
	if err != nil {
		_ = bus.Close()
		return nil, nil, nil, nil, nil, err
	}

	var counts eventCounts
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for range counter.C {
			counts.recordReceived()
		}
	}()
	go func() {
		defer wg.Done()
		for e := range logger.C {
			log.Printf("node=%s event consumer=logger kind=%s id=%s origin=%s name=%q", c.ID, e.Kind, e.ID, e.Origin, e.Name)
		}
	}()
	go func() {
		defer wg.Done()
		for e := range peerLogger.C {
			log.Printf("node=%s event consumer=peer-logger kind=%s id=%s origin=%s name=%q", c.ID, e.Kind, e.ID, e.Origin, e.Name)
		}
	}()

	mux.HandleFunc("/v1/events/stats", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			httpapi.ErrorJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, counts.snapshot())
	})

	start := time.Now().UnixNano()
	var seq atomic.Uint64
	added := func(f model.FileMetadata) {
		e := events.Event{
			ID:     fmt.Sprintf("%d-%d", start, seq.Add(1)),
			Kind:   events.KindFileAdded,
			Origin: c.ID,
			Name:   f.Name,
		}
		d, err := bus.Publish(e)
		counts.recordPublish(d, err)
		if err != nil {
			log.Printf("node=%s event publish failed id=%s name=%q: %v", c.ID, e.ID, e.Name, err)
			return
		}
		log.Printf("node=%s event published kind=%s id=%s name=%q delivered=%d dropped=%d", c.ID, e.Kind, e.ID, e.Name, d.Delivered, d.Dropped)
	}
	// The Week 10 completion event publisher: the same ID scheme, its
	// own kind. Forwarders listen only to KindFileAdded, so a synced
	// completion never leaves this node.
	synced := func(m storage.Metadata) {
		e := events.Event{
			ID:     fmt.Sprintf("%d-%d", start, seq.Add(1)),
			Kind:   events.KindFileSynced,
			Origin: c.ID,
			Name:   m.Name,
		}
		d, err := bus.Publish(e)
		counts.recordPublish(d, err)
		if err != nil {
			log.Printf("node=%s event publish failed id=%s name=%q: %v", c.ID, e.ID, e.Name, err)
			return
		}
		log.Printf("node=%s event published kind=%s id=%s name=%q delivered=%d dropped=%d", c.ID, e.Kind, e.ID, e.Name, d.Delivered, d.Dropped)
	}
	stop := func() {
		_ = bus.Close()
		wg.Wait()
		s := counts.snapshot()
		log.Printf("node=%s event bus closed: published=%d delivered=%d dropped=%d", c.ID, s.Published, s.Delivered, s.Dropped)
	}
	return bus, &counts, added, synced, stop, nil
}
