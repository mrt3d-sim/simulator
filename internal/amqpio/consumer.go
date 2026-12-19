package amqpio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/mrt3d-sim/simulator/internal/command"
	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/logging"
	"github.com/mrt3d-sim/simulator/internal/world"
)

// SubmitFunc applies one command and returns its result, e.g. (*engine.Engine).Submit.
type SubmitFunc func(context.Context, contracts.Command) (world.Result, error)

// Consume answers commands from the durable queue until ctx ends (returns nil) or submit fails
// (the delivery is requeued and the error returned). It waits for a connection, re-declares the
// queue and resumes consuming after every reconnect.
func Consume(ctx context.Context, c *Conn, queue string, submit SubmitFunc) error {
	var gen uint64
	for {
		s, g, err := c.await(ctx, gen)
		if err != nil {
			if errors.Is(err, ErrDisconnected) || ctx.Err() != nil {
				return nil
			}
			return err
		}
		gen = g
		deliveries, err := subscribe(s.cmd, queue)
		if err != nil {
			c.log.Warn("command consumer setup failed, waiting for reconnect", "queue", queue, "err", err)
			continue
		}
		if err := serve(ctx, c, s, deliveries, submit); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
	}
}

func subscribe(ch Channel, queue string) (<-chan amqp.Delivery, error) {
	if _, err := ch.QueueDeclare(queue, true, false, false, false, nil); err != nil {
		return nil, fmt.Errorf("declare queue %s: %w", queue, err)
	}
	if err := ch.Qos(1, 0, false); err != nil {
		return nil, fmt.Errorf("set prefetch: %w", err)
	}
	d, err := ch.Consume(queue, "", false, false, false, false, nil)
	if err != nil {
		return nil, fmt.Errorf("consume %s: %w", queue, err)
	}
	return d, nil
}

// serve handles deliveries until the channel closes or ctx ends (nil), or submit fails (error).
func serve(ctx context.Context, c *Conn, s *session, deliveries <-chan amqp.Delivery, submit SubmitFunc) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case d, ok := <-deliveries:
			if !ok {
				return nil
			}
			if err := handle(ctx, c, s, d, submit); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		}
	}
}

func handle(ctx context.Context, c *Conn, s *session, d amqp.Delivery, submit SubmitFunc) error {
	if id, _ := d.Headers[logging.RequestIDHeader].(string); logging.ValidRequestID(id) {
		ctx = logging.WithRequestID(ctx, id)
	}
	cmd, name, reason, err := command.Decode(d.Body, d.CorrelationId, d.ReplyTo)
	if err != nil {
		// The error text may quote body content; log only its shape.
		c.log.WarnContext(ctx, "command dropped: undecodable", "body_bytes", len(d.Body), "has_reply_to", d.ReplyTo != "")
		if nerr := d.Nack(false, false); nerr != nil {
			c.log.WarnContext(ctx, "nack command", "err", nerr)
		}
		return nil
	}
	var corr contracts.CorrelationId
	if err := corr.UnmarshalText([]byte(d.CorrelationId)); err != nil {
		return fmt.Errorf("parse correlation id: %w", err)
	}
	var reply any
	if reason != "" {
		reply = contracts.CommandReject{CorrelationId: corr, Status: contracts.Reject, Command: name, Reason: reason}
	} else {
		res, err := submit(ctx, cmd)
		if err != nil {
			if nerr := d.Nack(false, true); nerr != nil {
				c.log.WarnContext(ctx, "requeue command", "command", string(name), "err", nerr)
			}
			return fmt.Errorf("submit %s: %w", name, err)
		}
		switch {
		case res.Ack != nil:
			reply = res.Ack
		case res.Reject != nil:
			reply = res.Reject
		default:
			reply = contracts.CommandReject{CorrelationId: corr, Status: contracts.Reject, Command: name,
				Reason: contracts.ReasonKeyInternalError}
		}
	}
	body, err := json.Marshal(reply)
	if err != nil {
		return fmt.Errorf("marshal %s reply: %w", name, err)
	}
	if s.blocked.Load() {
		// A write now could hang this goroutine (amqp091 ignores the deadline on a blocked socket);
		// the caller times out instead.
		c.log.WarnContext(ctx, "command reply skipped, broker blocked", "command", string(name))
	} else {
		pctx, cancel := context.WithTimeout(ctx, publishTimeout)
		err = s.cmd.PublishWithContext(pctx, "", d.ReplyTo, false, false, amqp.Publishing{
			ContentType:   "application/json",
			CorrelationId: d.CorrelationId,
			Body:          body,
		})
		cancel()
		if err != nil {
			c.log.WarnContext(ctx, "publish command reply", "command", string(name), "err", err)
		}
	}
	if err := d.Ack(false); err != nil {
		c.log.WarnContext(ctx, "ack command", "command", string(name), "err", err)
	}
	return nil
}
