//go:build integration

package amqpio

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/world"
)

func brokerURL(t *testing.T) string {
	t.Helper()
	u := os.Getenv("SIM_TEST_AMQP_URL")
	if u == "" {
		t.Skip("SIM_TEST_AMQP_URL not set")
	}
	return u
}

func randHex() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func TestIntegrationPublishAndReply(t *testing.T) {
	raw := brokerURL(t)
	exchange, queue := "it.amqpio.events."+randHex(), "it.amqpio.commands."+randHex()
	buf := &syncBuf{}
	c := NewConn(raw, slog.New(slog.NewTextHandler(buf, nil)))
	defer c.Close()

	conn, err := amqp.Dial(raw)
	if err != nil {
		t.Fatal("dial broker failed")
	}
	defer conn.Close()
	ch, err := conn.Channel()
	if err != nil {
		t.Fatalf("channel: %v", err)
	}
	defer func() {
		_, _ = ch.QueueDelete(queue, false, false, false)
		_ = ch.ExchangeDelete(exchange, false, false)
	}()
	if err := ch.ExchangeDeclare(exchange, "topic", true, false, false, false, nil); err != nil {
		t.Fatalf("declare exchange: %v", err)
	}
	evq, err := ch.QueueDeclare("", false, true, true, false, nil)
	if err != nil {
		t.Fatalf("declare: %v", err)
	}
	if err := ch.QueueBind(evq.Name, "delta", exchange, false, nil); err != nil {
		t.Fatalf("bind: %v", err)
	}
	events, err := ch.Consume(evq.Name, "", true, true, false, false, nil)
	if err != nil {
		t.Fatalf("consume: %v", err)
	}

	p := NewPublisher(c, exchange)
	deadline := time.Now().Add(10 * time.Second)
	for p.Publish("delta", []byte(`{"n":1}`)) != nil {
		if time.Now().After(deadline) {
			t.Fatalf("publisher never connected: %s", buf.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case d := <-events:
		if d.RoutingKey != "delta" || d.ContentType != "application/json" || string(d.Body) != `{"n":1}` {
			t.Fatalf("event %q %q %s", d.RoutingKey, d.ContentType, d.Body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_ = Consume(ctx, c, queue, func(_ context.Context, cmd contracts.Command) (world.Result, error) {
			v, err := cmd.ValueByDiscriminator()
			if err != nil {
				return world.Result{}, err
			}
			pc := v.(contracts.PauseCommand)
			return world.Result{Ack: &contracts.CommandAck{Command: contracts.CommandNamePause,
				CorrelationId: pc.CorrelationId, Status: contracts.CommandAckStatusAck}}, nil
		})
	}()
	if _, err := ch.QueueDeclare(queue, true, false, false, false, nil); err != nil {
		t.Fatalf("declare command queue: %v", err)
	}
	rq, err := ch.QueueDeclare("", false, true, true, false, nil)
	if err != nil {
		t.Fatalf("declare reply queue: %v", err)
	}
	replies, err := ch.Consume(rq.Name, "", true, true, false, false, nil)
	if err != nil {
		t.Fatalf("consume replies: %v", err)
	}
	err = ch.PublishWithContext(ctx, "", queue, false, false, amqp.Publishing{
		ContentType: "application/json", CorrelationId: corrA, ReplyTo: rq.Name,
		Body: []byte(`{"command":"pause","correlation_id":"` + corrA + `"}`),
	})
	if err != nil {
		t.Fatalf("publish command: %v", err)
	}
	select {
	case d := <-replies:
		if d.CorrelationId != corrA || !strings.Contains(string(d.Body), `"status":"ack"`) {
			t.Fatalf("reply %q %s", d.CorrelationId, d.Body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no reply")
	}
}

// TestIntegrationAuthFailureRedacted checks a real amqp091 auth error never logs the credential.
func TestIntegrationAuthFailureRedacted(t *testing.T) {
	u, err := url.Parse(brokerURL(t))
	if err != nil {
		t.Fatal("SIM_TEST_AMQP_URL does not parse")
	}
	pass := "wrong" + randHex()
	bad := "amqp://guest:" + pass + "@" + u.Host + u.Path
	buf := &syncBuf{}
	c := NewConn(bad, slog.New(slog.NewTextHandler(buf, nil)))
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(buf.String(), "reconnecting") {
		if time.Now().After(deadline) {
			c.Close()
			t.Fatal("no reconnecting log")
		}
		time.Sleep(20 * time.Millisecond)
	}
	c.Close()
	if strings.Contains(buf.String(), pass) {
		t.Fatalf("log leaks the credential: %s", buf.String())
	}
	t.Logf("auth failure log: %s", strings.TrimSpace(buf.String()))
}
