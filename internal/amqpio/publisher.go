package amqpio

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// ErrDropped is returned when the publish queue is full and the event is dropped.
var ErrDropped = errors.New("amqpio: publish queue full, event dropped")

const (
	// publishQueueSize bounds events waiting for the broker (about 17 s at 60x).
	publishQueueSize = 1024
	// publishTimeout is passed to PublishWithContext. amqp091 does not honour it once a socket
	// write blocks, which is why the engine only ever enqueues and never waits for the broker.
	publishTimeout = time.Second
	// publisherCloseTimeout bounds Close when the writer is stuck in a blocked socket write.
	publisherCloseTimeout = 3 * time.Second
)

type event struct {
	kind string
	body []byte
}

// Publisher is the engine sink for the events exchange: routing key = event kind
// (`snapshot` / `delta`). Publish only enqueues; a background goroutine writes to the broker, so
// a stalled or throttled broker never holds the engine loop.
type Publisher struct {
	c            *Conn
	exchange     string
	queue        chan event
	closeTimeout time.Duration

	dropping atomic.Bool
	dropped  atomic.Int64
	resync   atomic.Pointer[func()]
	// needResync is set by drops on a live connection (overflow, blocked, failed write); drops
	// while disconnected are covered by Watch's connect call.
	needResync atomic.Bool

	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{}
}

// NewPublisher returns a sink publishing to exchange, declared as a durable topic exchange on
// every new connection. Close stops it.
func NewPublisher(c *Conn, exchange string) *Publisher {
	p := &Publisher{
		c: c, exchange: exchange, queue: make(chan event, publishQueueSize), closeTimeout: publisherCloseTimeout,
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	go p.drain()
	return p
}

// Close stops the background writer; queued events are discarded. It waits at most
// closeTimeout: a writer stuck in a blocked socket write is abandoned (closing the connection
// unblocks it). Publish after Close never blocks: it drops once the queue is full.
func (p *Publisher) Close() {
	p.stopOnce.Do(func() { close(p.stop) })
	select {
	case <-p.done:
	case <-time.After(p.closeTimeout):
		p.c.log.Warn("publisher did not stop, abandoning a stuck broker write")
	}
}

// Publish enqueues one event without waiting for the broker. While the broker is down or
// blocked it returns ErrDisconnected; when the queue is full, ErrDropped. Drops are counted and
// logged once per outage.
func (p *Publisher) Publish(kind string, body []byte) error {
	s, _, err := p.c.current()
	if err != nil {
		p.drop("broker disconnected", false)
		return ErrDisconnected
	}
	if s.blocked.Load() {
		p.drop("broker blocked", true)
		return ErrDisconnected
	}
	select {
	case p.queue <- event{kind, body}:
		return nil
	default:
		p.drop("publish queue full", true)
		return ErrDropped
	}
}

// Watch calls onConnect once for every new broker connection (first connect and each
// reconnect) until ctx ends or the connection is closed, and again whenever publishing resumes
// after drops on the same connection (queue overflow, broker unblocked). The simulator uses it
// to publish a fresh snapshot, so consumers get a base right away.
func (p *Publisher) Watch(ctx context.Context, onConnect func()) {
	p.resync.Store(&onConnect)
	defer p.resync.Store(nil)
	var gen uint64
	for {
		_, g, err := p.c.await(ctx, gen)
		if err != nil {
			return
		}
		gen = g
		p.needResync.Store(false)
		onConnect()
	}
}

func (p *Publisher) drop(why string, live bool) {
	p.dropped.Add(1)
	if live {
		p.needResync.Store(true)
	}
	if p.dropping.CompareAndSwap(false, true) {
		p.c.log.Warn("events dropped, " + why)
	}
}

func (p *Publisher) drain() {
	defer close(p.done)
	var declared uint64
	for {
		var ev event
		select {
		case <-p.stop:
			return
		case ev = <-p.queue:
		}
		s, gen, err := p.c.current()
		if err != nil {
			p.drop("broker disconnected", false)
			continue
		}
		if s.blocked.Load() {
			p.drop("broker blocked", true)
			continue
		}
		if declared != gen {
			if err := s.ch.ExchangeDeclare(p.exchange, "topic", true, false, false, false, nil); err != nil {
				p.drop("exchange declare failed", true)
				p.c.log.Warn("declare exchange", "exchange", p.exchange, "err", err)
				continue
			}
			declared = gen
		}
		ctx, cancel := context.WithTimeout(context.Background(), publishTimeout)
		err = s.ch.PublishWithContext(ctx, p.exchange, ev.kind, false, false, amqp.Publishing{
			ContentType: "application/json",
			Body:        ev.body,
		})
		cancel()
		if err != nil {
			if !p.dropping.Load() {
				p.c.log.Warn("publish event", "kind", ev.kind, "err", err)
			}
			p.drop("publish failed", true)
			continue
		}
		if p.dropping.CompareAndSwap(true, false) {
			p.c.log.Info("events publishing resumed", "dropped", p.dropped.Swap(0))
			if f := p.resync.Load(); f != nil && p.needResync.Swap(false) {
				(*f)()
			}
		}
	}
}
