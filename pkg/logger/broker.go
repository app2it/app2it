// Package logger distributes bounded, replayable application and build logs.
package logger

import (
	"errors"
	"fmt"
	"github.com/appit-platform/appit/internal/ids"
	"strconv"
	"strings"
	"sync"
	"time"
)

var ErrClosed = errors.New("log broker closed")
var ErrSubscribers = errors.New("too many log subscribers")
var ErrCursor = errors.New("invalid log cursor")

// Event identifies one log fragment. IDs are monotonic across all streams so
// reconnecting after eviction never confuses old and new events.
type Event struct {
	CloudID string    `json:"cloud_id,omitempty"`
	ID      uint64    `json:"id"`
	Time    time.Time `json:"time"`
	Source  string    `json:"source"`
	Message string    `json:"message"`
}

type stream struct {
	seen           map[string]struct{}
	history        []Event
	bytes          int
	droppedThrough uint64
	touched        uint64
	subscribers    map[chan Event]struct{}
}

// Broker bounds both retained streams and bytes per stream. Publishers never
// block on readers: a full subscriber queue disconnects that reader, which can
// reconnect and replay retained events using its last event ID.
type Broker struct {
	mu                          sync.Mutex
	streams                     map[string]*stream
	epoch                       string
	next                        uint64
	maxStreams, maxBytes, queue int
	closed                      bool
}

func NewBroker(maxStreams, maxBytes, queue int) *Broker {
	if maxStreams < 1 {
		maxStreams = 256
	}
	if maxBytes < 1 {
		maxBytes = 1 << 20
	}
	if maxBytes < 256 {
		maxBytes = 256
	}
	if queue < 1 {
		queue = 128
	}
	return &Broker{epoch: ids.New("logs"), streams: make(map[string]*stream), maxStreams: maxStreams, maxBytes: maxBytes, queue: queue}
}

// Publish retains the newest fragment, truncating an oversized message to the
// configured byte budget. Stream keys must be resolved from authorized project
// and deployment identities by callers, never trusted directly from a viewer.
func (b *Broker) Publish(key, source, message string) error {
	return b.PublishEvent(key, Event{Time: time.Now().UTC(), Source: source, Message: message})
}

// PublishEvent preserves runtime timestamps and deduplicates retained CloudWatch IDs.
func (b *Broker) PublishEvent(key string, event Event) error {
	if len(event.CloudID) > 128 {
		return errors.New("CloudWatch event ID exceeds size limit")
	}
	source, message := event.Source, event.Message
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrClosed
	}
	s := b.get(key)
	if event.CloudID != "" {
		if _, ok := s.seen[event.CloudID]; ok {
			return nil
		}
		s.seen[event.CloudID] = struct{}{}
	}
	b.next++
	if len(source) > 32 {
		source = source[:32]
	}
	budget := b.maxBytes - len(source) - len(event.CloudID) - 64
	if budget < 0 {
		budget = 0
	}
	if len(message) > budget {
		message = message[len(message)-budget:]
	}
	event.ID = b.next
	event.Source = source
	event.Message = message
	s.touched = b.next
	s.history = append(s.history, event)
	s.bytes += size(event)
	for s.bytes > b.maxBytes && len(s.history) > 1 {
		delete(s.seen, s.history[0].CloudID)
		s.droppedThrough = s.history[0].ID
		s.bytes -= size(s.history[0])
		s.history[0] = Event{}
		s.history = s.history[1:]
	}
	// Each fragment, including metadata, fits the byte budget.
	for ch := range s.subscribers {
		select {
		case ch <- event:
		default:
			close(ch)
			delete(s.subscribers, ch)
		}
	}
	return nil
}
func size(e Event) int { return len(e.Message) + len(e.Source) + len(e.CloudID) + 64 }

// Subscribe atomically captures replay and starts a live subscription, leaving
// no gap between them. Call cancel when the HTTP request ends. A closed channel
// means the broker closed, the stream was evicted, or the reader fell behind.
func (b *Broker) Cursor(id uint64) string { return fmt.Sprintf("%s:%d", b.epoch, id) }

// SubscribeCursor reports a retention gap after restart, history truncation,
// or eviction. A gap replays all currently retained output instead of skipping it.
func (b *Broker) SubscribeCursor(key, cursor string) ([]Event, <-chan Event, func(), bool, error) {
	var after uint64
	epoch := b.epoch
	if cursor != "" {
		parts := strings.Split(cursor, ":")
		if len(parts) != 2 {
			return nil, nil, nil, false, ErrCursor
		}
		var err error
		after, err = strconv.ParseUint(parts[1], 10, 64)
		if err != nil {
			return nil, nil, nil, false, ErrCursor
		}
		epoch = parts[0]
	}
	return b.subscribe(key, after, epoch, cursor != "")
}
func (b *Broker) Subscribe(key string, after uint64) ([]Event, <-chan Event, func(), error) {
	replay, ch, cancel, _, err := b.subscribe(key, after, b.epoch, after > 0)
	return replay, ch, cancel, err
}
func (b *Broker) subscribe(key string, after uint64, epoch string, reconnect bool) ([]Event, <-chan Event, func(), bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, nil, nil, false, ErrClosed
	}
	_, exists := b.streams[key]
	s := b.get(key)
	gap := reconnect && (epoch != b.epoch || !exists || after < s.droppedThrough || after > b.next)
	if gap {
		after = 0
	}
	if len(s.subscribers) >= 128 {
		return nil, nil, nil, false, ErrSubscribers
	}
	replay := make([]Event, 0, len(s.history))
	for _, event := range s.history {
		if event.ID > after {
			replay = append(replay, event)
		}
	}
	ch := make(chan Event, b.queue)
	s.subscribers[ch] = struct{}{}
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if _, ok := s.subscribers[ch]; ok {
				delete(s.subscribers, ch)
				close(ch)
			}
		})
	}
	return replay, ch, cancel, gap, nil
}
func (b *Broker) get(key string) *stream {
	if s := b.streams[key]; s != nil {
		return s
	}
	if len(b.streams) >= b.maxStreams {
		var oldest string
		var minimum uint64
		first := true
		for key, s := range b.streams {
			if first || s.touched < minimum {
				oldest, minimum, first = key, s.touched, false
			}
		}
		for ch := range b.streams[oldest].subscribers {
			close(ch)
			delete(b.streams[oldest].subscribers, ch)
		}
		delete(b.streams, oldest)
	}
	s := &stream{seen: make(map[string]struct{}), subscribers: make(map[chan Event]struct{}), touched: b.next}
	b.streams[key] = s
	return s
}
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for _, s := range b.streams {
		for ch := range s.subscribers {
			close(ch)
			delete(s.subscribers, ch)
		}
	}
	b.streams = nil
}
