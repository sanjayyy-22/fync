package main

import "sync"

// Hub fans out "something changed" notifications to each user's open /events streams.
// Events carry no payload: clients just refetch, which keeps the protocol trivial and robust.
type Hub struct {
	mu   sync.Mutex
	subs map[string]map[chan string]struct{}
}

func newHub() *Hub { return &Hub{subs: map[string]map[chan string]struct{}{}} }

func (h *Hub) Subscribe(userID string) (<-chan string, func()) {
	ch := make(chan string, 8)
	h.mu.Lock()
	if h.subs[userID] == nil {
		h.subs[userID] = map[chan string]struct{}{}
	}
	h.subs[userID][ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs[userID], ch)
		if len(h.subs[userID]) == 0 {
			delete(h.subs, userID)
		}
		h.mu.Unlock()
	}
}

func (h *Hub) Publish(userID, topic string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs[userID] {
		select {
		case ch <- topic:
		default: // subscriber already has pending notifications; dropping is fine
		}
	}
}