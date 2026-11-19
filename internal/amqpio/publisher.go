package amqpio

import (
	"context"
	"fmt"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// publishTimeout bounds one publish so a stalled broker never holds the engine loop for long.
const publishTimeout = time.Second

// Publisher is the engine sink for the events exchange: routing key = event kind
// (`snapshot` / `delta`). Only the engine goroutine calls Publish.
type Publisher struct {
	c        *Conn
	exchange string
	declared uint64 // connection generation the exchange was declared on
	dropping bool
}

// NewPublisher returns a sink publishing to exchange, declared as a durable topic exchange on
// every new connection.
func NewPublisher(c *Conn, exchange string) *Publisher {
	return &Publisher{c: c, exchange: exchange}
}

// Publish sends one event. While the broker is down it returns ErrDisconnected and logs the drop
// once per outage.
func (p *Publisher) Publish(kind string, body []byte) error {
	s, gen, err := p.c.current()
	if err != nil {
		if !p.dropping {
			p.dropping = true
			p.c.log.Warn("events dropped, broker disconnected")
		}
		return ErrDisconnected
	}
	p.dropping = false
	if p.declared != gen {
		if err := s.ch.ExchangeDeclare(p.exchange, "topic", true, false, false, false, nil); err != nil {
			return fmt.Errorf("declare exchange %s: %w", p.exchange, err)
		}
		p.declared = gen
	}
	ctx, cancel := context.WithTimeout(context.Background(), publishTimeout)
	defer cancel()
	err = s.ch.PublishWithContext(ctx, p.exchange, kind, false, false, amqp.Publishing{
		ContentType: "application/json",
		Body:        body,
	})
	if err != nil {
		return fmt.Errorf("publish %s: %w", kind, err)
	}
	return nil
}
