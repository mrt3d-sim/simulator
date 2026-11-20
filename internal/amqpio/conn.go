// Package amqpio publishes simulator events to RabbitMQ and answers commands from the command
// queue (SIM-20, SIM-21, SIM-22). The broker URL may carry userinfo: it is never logged, and dial
// errors are redacted before they reach a log.
package amqpio

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// ErrDisconnected is returned while no broker connection is up.
var ErrDisconnected = errors.New("amqpio: broker disconnected")

// errInvalidURL replaces any URL parse error: its text could quote the userinfo.
var errInvalidURL = errors.New("invalid broker URL")

const (
	minBackoff  = time.Second
	maxBackoff  = 10 * time.Second
	dialTimeout = 3 * time.Second
	// closeDeadline bounds connection close, which otherwise waits behind a stuck socket write.
	closeDeadline = 2 * time.Second
)

// Channel is the part of *amqp.Channel the publisher and consumer use.
type Channel interface {
	ExchangeDeclare(name, kind string, durable, autoDelete, internal, noWait bool, args amqp.Table) error
	QueueDeclare(name string, durable, autoDelete, exclusive, noWait bool, args amqp.Table) (amqp.Queue, error)
	Qos(prefetchCount, prefetchSize int, global bool) error
	Consume(queue, consumer string, autoAck, exclusive, noLocal, noWait bool, args amqp.Table) (<-chan amqp.Delivery, error)
	PublishWithContext(ctx context.Context, exchange, key string, mandatory, immediate bool, msg amqp.Publishing) error
}

// session is one live connection and its channel. closed is closed when either goes down;
// blocked is true while the broker throttles the connection (connection.blocked).
type session struct {
	ch      Channel // events: used only by the publisher's writer goroutine
	cmd     Channel // commands: used only by the consumer goroutine (consume, replies)
	closed  <-chan struct{}
	close   func()
	blocked atomic.Bool
}

// Conn keeps one broker connection up in the background, re-dialing with backoff after a loss.
type Conn struct {
	dial     func() (*session, error)
	log      *slog.Logger
	min, max time.Duration

	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{}

	mu      sync.Mutex
	cur     *session
	gen     uint64
	changed chan struct{} // closed and replaced on every connect and disconnect
}

// NewConn starts dialing url in the background. Close stops it.
func NewConn(rawURL string, log *slog.Logger) *Conn {
	return newConn(func() (*session, error) { return dialURL(rawURL) }, log, minBackoff, maxBackoff)
}

func newConn(dial func() (*session, error), log *slog.Logger, minB, maxB time.Duration) *Conn {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	c := &Conn{
		dial: dial, log: log, min: minB, max: maxB,
		stop: make(chan struct{}), done: make(chan struct{}), changed: make(chan struct{}),
	}
	go c.loop()
	return c
}

// Close stops re-dialing and closes the current connection.
func (c *Conn) Close() {
	c.stopOnce.Do(func() { close(c.stop) })
	<-c.done
}

// Channel returns the current channel, or ErrDisconnected while down.
func (c *Conn) Channel() (Channel, error) {
	s, _, err := c.current()
	if err != nil {
		return nil, err
	}
	return s.ch, nil
}

func (c *Conn) current() (*session, uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cur == nil {
		return nil, c.gen, ErrDisconnected
	}
	return c.cur, c.gen, nil
}

// await blocks until a connection newer than after is up, then returns it with its generation.
func (c *Conn) await(ctx context.Context, after uint64) (*session, uint64, error) {
	for {
		c.mu.Lock()
		s, gen, changed := c.cur, c.gen, c.changed
		c.mu.Unlock()
		if s != nil && gen != after {
			return s, gen, nil
		}
		select {
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		case <-c.stop:
			return nil, 0, ErrDisconnected
		case <-changed:
		}
	}
}

func (c *Conn) loop() {
	defer close(c.done)
	delay := c.min
	connected := false
	for {
		s, err := c.dial()
		if err != nil {
			c.log.Warn("broker unreachable, reconnecting", "retry_in", delay.String(), "err", err)
			select {
			case <-c.stop:
				return
			case <-time.After(delay):
			}
			delay = min(2*delay, c.max)
			continue
		}
		upAt := time.Now()
		c.mu.Lock()
		c.cur = s
		c.gen++
		c.notify()
		c.mu.Unlock()
		if connected {
			c.log.Info("reconnected")
		} else {
			c.log.Info("broker connected")
		}
		connected = true

		select {
		case <-c.stop:
			c.clear()
			s.close()
			return
		case <-s.closed:
		}
		c.clear()
		s.close()
		if time.Since(upAt) >= c.max {
			delay = c.min
			c.log.Warn("broker connection lost, reconnecting")
			continue
		}
		// A session that dies right away (refused declare, access refused) keeps backing off.
		c.log.Warn("broker connection lost, reconnecting", "retry_in", delay.String())
		select {
		case <-c.stop:
			return
		case <-time.After(delay):
		}
		delay = min(2*delay, c.max)
	}
}

func (c *Conn) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cur = nil
	c.notify()
}

// notify wakes every await; c.mu must be held.
func (c *Conn) notify() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// ValidURL reports whether rawURL is a broker URL amqp091 accepts.
func ValidURL(rawURL string) bool {
	_, err := amqp.ParseURI(rawURL)
	return err == nil
}

func dialURL(rawURL string) (*session, error) {
	if !ValidURL(rawURL) {
		return nil, &redactedError{msg: "amqp dial amqp://redacted: " + errInvalidURL.Error(), err: errInvalidURL}
	}
	conn, err := amqp.DialConfig(rawURL, amqp.Config{
		Heartbeat: 10 * time.Second,
		Locale:    "en_US",
		Dial:      amqp.DefaultDial(dialTimeout),
	})
	if err != nil {
		return nil, redactErr(rawURL, err)
	}
	// One channel per goroutine: concurrent publishes and RPCs (basic.qos) on a shared channel
	// interleave frames and the broker closes the connection with UNEXPECTED_FRAME.
	ch, err := conn.Channel()
	if err != nil {
		_ = conn.Close()
		return nil, redactErr(rawURL, err)
	}
	cmd, err := conn.Channel()
	if err != nil {
		_ = conn.Close()
		return nil, redactErr(rawURL, err)
	}
	closed := make(chan struct{})
	connClosed := conn.NotifyClose(make(chan *amqp.Error, 1))
	chClosed := ch.NotifyClose(make(chan *amqp.Error, 1))
	cmdClosed := cmd.NotifyClose(make(chan *amqp.Error, 1))
	go func() {
		select {
		case <-connClosed:
		case <-chClosed:
		case <-cmdClosed:
		}
		close(closed)
	}()
	s := &session{ch: ch, cmd: cmd, closed: closed, close: func() { _ = conn.CloseDeadline(time.Now().Add(closeDeadline)) }}
	blocked := conn.NotifyBlocked(make(chan amqp.Blocking, 4))
	go func() {
		for b := range blocked {
			s.blocked.Store(b.Active)
		}
	}()
	return s, nil
}

// redact returns rawURL without userinfo.
func redact(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return "amqp://redacted"
	}
	u.User = nil
	return u.String()
}

// redactedError carries a sanitised message and still unwraps to the original error.
type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }

// redactErr wraps err with a message that has rawURL and its userinfo removed.
func redactErr(rawURL string, err error) error {
	msg := err.Error()
	safe := redact(rawURL)
	if rawURL != "" {
		msg = strings.ReplaceAll(msg, rawURL, safe)
		msg = strings.ReplaceAll(msg, quoteInner(rawURL), safe)
	}
	if u, perr := url.Parse(rawURL); perr == nil && u.User != nil {
		info := u.User.String()
		parts := []string{info}
		if _, secret, ok := strings.Cut(info, ":"); ok && secret != "" {
			parts = append(parts, secret)
			if raw, err := url.PathUnescape(secret); err == nil {
				parts = append(parts, raw)
			}
		}
		for _, s := range parts {
			if s != "" {
				msg = strings.ReplaceAll(msg, s, "xxxxx")
				msg = strings.ReplaceAll(msg, quoteInner(s), "xxxxx")
			}
		}
	}
	return &redactedError{msg: "amqp dial " + safe + ": " + msg, err: err}
}

// quoteInner is s as it appears inside a %q-formatted string.
func quoteInner(s string) string {
	q := strconv.Quote(s)
	return q[1 : len(q)-1]
}
