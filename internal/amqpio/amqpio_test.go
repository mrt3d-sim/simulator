package amqpio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/mrt3d-sim/simulator/internal/contracts"
	"github.com/mrt3d-sim/simulator/internal/logging"
	"github.com/mrt3d-sim/simulator/internal/world"
)

func userinfoURL(user, pass, rest string) string {
	return "amqp://" + user + ":" + pass + "@" + rest
}

func TestRedact(t *testing.T) {
	pass := "p" + "w"
	tests := []struct{ in, want string }{
		{userinfoURL("u", pass, "h:5672/"), "amqp://h:5672/"},
		{"amqp://h:5672/", "amqp://h:5672/"},
		{"amqp://" + "u@h/vh", "amqp://h/vh"},
		{"::not a url::" + pass, "amqp://redacted"},
	}
	for _, tc := range tests {
		if got := redact(tc.in); got != tc.want {
			t.Errorf("redact(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRedactErrorHidesUserinfo(t *testing.T) {
	pass := "hunter" + "2"
	u := userinfoURL("bob", pass, "h:5672/")
	inner := fmt.Errorf("dial %s: refused (user bob:%s)", u, pass)
	err := redactErr(u, inner)
	if strings.Contains(err.Error(), pass) {
		t.Fatalf("error text leaks the credential: %s", err)
	}
	if !errors.Is(err, inner) {
		t.Fatalf("redacted error does not wrap the original")
	}

	quoted := redactErr(u, fmt.Errorf("parse %q: bad", u))
	if strings.Contains(quoted.Error(), pass) {
		t.Fatalf("quoted URL leaks the credential: %s", quoted)
	}
}

// TestDialUnparseableURLHidesUserinfo covers secrets with characters that break URL parsing
// (unencoded #, /, ?, quote, backslash): no fragment of the secret may reach the error text.
func TestDialUnparseableURLHidesUserinfo(t *testing.T) {
	for _, sep := range []string{"#", "/", "?", `"`, `\\`} {
		head, tail := "Zq9"+"Kp", "Xw7"+"Lm"
		raw := userinfoURL("bob", head+sep+tail, "127.0.0.1:1/")
		_, err := dialURL(raw)
		if err == nil {
			t.Fatalf("sep %q: dial succeeded", sep)
		}
		if msg := err.Error(); strings.Contains(msg, head) || strings.Contains(msg, tail) {
			t.Fatalf("sep %q: error leaks part of the credential: %s", sep, msg)
		}
	}
}

func TestValidURL(t *testing.T) {
	pass := "Zq9" + "#Xw7"
	for in, want := range map[string]bool{
		"amqp://127.0.0.1:5672/":          true,
		userinfoURL("u", "pw", "h:5672/"): true,
		userinfoURL("u", pass, "h:5672/"): false,
		"http://h/":                       false,
		"":                                false,
	} {
		if got := ValidURL(in); got != want {
			t.Errorf("ValidURL(case %d chars) = %v, want %v", len(in), got, want)
		}
	}
}

type fakeAck struct {
	mu    sync.Mutex
	acks  []uint64
	nacks map[uint64]bool // tag -> requeue
}

func (a *fakeAck) Ack(tag uint64, _ bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.acks = append(a.acks, tag)
	return nil
}

func (a *fakeAck) Nack(tag uint64, _ bool, requeue bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.nacks == nil {
		a.nacks = map[uint64]bool{}
	}
	a.nacks[tag] = requeue
	return nil
}

func (a *fakeAck) Reject(tag uint64, requeue bool) error { return a.Nack(tag, false, requeue) }

type published struct {
	exchange, key string
	msg           amqp.Publishing
}

type fakeChannel struct {
	mu         sync.Mutex
	pubs       []published
	exchanges  []string
	queues     []string
	qos        int
	deliveries chan amqp.Delivery
	block      chan struct{} // when set, PublishWithContext waits on it and ignores ctx, like a stuck socket write
}

func (f *fakeChannel) ExchangeDeclare(name, kind string, durable, autoDelete, internal, noWait bool, _ amqp.Table) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.exchanges = append(f.exchanges, fmt.Sprintf("%s/%s/%v", name, kind, durable))
	return nil
}

func (f *fakeChannel) QueueDeclare(name string, durable, autoDelete, exclusive, noWait bool, _ amqp.Table) (amqp.Queue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queues = append(f.queues, fmt.Sprintf("%s/%v", name, durable))
	return amqp.Queue{Name: name}, nil
}

func (f *fakeChannel) Qos(n, _ int, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.qos = n
	return nil
}

func (f *fakeChannel) Consume(string, string, bool, bool, bool, bool, amqp.Table) (<-chan amqp.Delivery, error) {
	return f.deliveries, nil
}

func (f *fakeChannel) PublishWithContext(_ context.Context, exchange, key string, _, _ bool, msg amqp.Publishing) error {
	if f.block != nil {
		<-f.block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pubs = append(f.pubs, published{exchange, key, msg})
	return nil
}

func (f *fakeChannel) published() []published {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]published(nil), f.pubs...)
}

type fakeSession struct {
	ch     *fakeChannel
	closed chan struct{}
	once   sync.Once
	sess   *session
}

func newFakeSession() *fakeSession {
	fs := &fakeSession{ch: &fakeChannel{deliveries: make(chan amqp.Delivery)}, closed: make(chan struct{})}
	fs.sess = &session{ch: fs.ch, cmd: fs.ch, closed: fs.closed, close: fs.drop}
	return fs
}

func (s *fakeSession) drop() { s.once.Do(func() { close(s.closed) }) }

func (s *fakeSession) session() *session { return s.sess }

// fakeDialer hands out queued sessions in order and fails when none is queued.
type fakeDialer struct {
	mu       sync.Mutex
	sessions []*fakeSession
}

func (d *fakeDialer) push(s *fakeSession) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sessions = append(d.sessions, s)
}

func (d *fakeDialer) dial() (*session, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.sessions) == 0 {
		return nil, errors.New("connection refused")
	}
	s := d.sessions[0]
	d.sessions = d.sessions[1:]
	return s.session(), nil
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func testConn(t *testing.T, d *fakeDialer) (*Conn, *syncBuf) {
	t.Helper()
	buf := &syncBuf{}
	c := newConn(d.dial, slog.New(slog.NewTextHandler(buf, nil)), time.Millisecond, 5*time.Millisecond)
	t.Cleanup(c.Close)
	return c, buf
}

const (
	corrA = "11111111-1111-4111-8111-111111111111"
	corrB = "22222222-2222-4222-8222-222222222222"
	corrC = "33333333-3333-4333-8333-333333333333"
)

func ackSubmit(_ context.Context, cmd contracts.Command) (world.Result, error) {
	v, err := cmd.ValueByDiscriminator()
	if err != nil {
		return world.Result{}, err
	}
	sp := v.(contracts.SetSpeedCommand)
	seq := contracts.Seq(7)
	return world.Result{Ack: &contracts.CommandAck{
		Command: contracts.CommandNameSetSpeed, CorrelationId: sp.CorrelationId,
		Status: contracts.CommandAckStatusAck, Seq: &seq,
	}}, nil
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestConsumerRepliesOncePerCommand(t *testing.T) {
	d := &fakeDialer{}
	fs := newFakeSession()
	d.push(fs)
	c, _ := testConn(t, d)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Consume(ctx, c, "q.cmd", ackSubmit) }()

	ack := &fakeAck{}
	deliver := func(tag uint64, corr, body string) {
		fs.ch.deliveries <- amqp.Delivery{
			Acknowledger: ack, DeliveryTag: tag, CorrelationId: corr, ReplyTo: "reply.q", Body: []byte(body),
		}
	}
	deliver(1, corrA, `{"command":"set_speed","correlation_id":"`+corrA+`","multiplier":5}`)
	deliver(2, corrB, `{not json`)
	deliver(3, corrC, `{"command":"pause","correlation_id":"`+corrC+`","extra":1}`)
	waitFor(t, "three settled deliveries", func() bool {
		ack.mu.Lock()
		defer ack.mu.Unlock()
		return len(ack.acks)+len(ack.nacks) == 3
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Consume: %v", err)
	}

	if got := fs.ch.queues; len(got) != 1 || got[0] != "q.cmd/true" {
		t.Errorf("queue declares %v, want one durable q.cmd", got)
	}
	if fs.ch.qos != 1 {
		t.Errorf("prefetch %d, want 1", fs.ch.qos)
	}
	if ack.nacks[2] != false || len(ack.nacks) != 1 {
		t.Errorf("nacks %v, want only tag 2 without requeue", ack.nacks)
	}
	if len(ack.acks) != 2 {
		t.Errorf("acks %v, want tags 1 and 3", ack.acks)
	}
	pubs := fs.ch.published()
	if len(pubs) != 2 {
		t.Fatalf("%d replies, want 2: %+v", len(pubs), pubs)
	}
	want := map[string]string{corrA: `"status":"ack"`, corrC: `"reason":"invalid_request"`}
	for _, p := range pubs {
		if p.exchange != "" || p.key != "reply.q" || p.msg.ContentType != "application/json" {
			t.Errorf("reply routing %q/%q content type %q", p.exchange, p.key, p.msg.ContentType)
		}
		frag, ok := want[p.msg.CorrelationId]
		if !ok {
			t.Errorf("unexpected reply correlation id %q", p.msg.CorrelationId)
			continue
		}
		delete(want, p.msg.CorrelationId)
		body := string(p.msg.Body)
		if !strings.Contains(body, frag) || !strings.Contains(body, `"correlation_id":"`+p.msg.CorrelationId+`"`) {
			t.Errorf("reply %s missing %s or correlation id", body, frag)
		}
	}
}

// failingReplies fails every publish, like a broker that closed the channel.
type failingReplies struct{ Channel }

func (failingReplies) PublishWithContext(context.Context, string, string, bool, bool, amqp.Publishing) error {
	return errors.New("channel closed")
}

// TestConsumerRequestID (decision 195): a valid X-Request-ID header reaches submit and the log
// lines about the command; without one the command works the same and logs no request_id.
func TestConsumerRequestID(t *testing.T) {
	for _, tc := range []struct {
		name    string
		headers amqp.Table
		want    string
	}{
		{"valid", amqp.Table{"X-Request-ID": "req-1"}, "req-1"},
		{"missing", nil, ""},
		{"invalid", amqp.Table{"X-Request-ID": "a b"}, ""},
		{"not a string", amqp.Table{"X-Request-ID": int32(7)}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			c := &Conn{log: logging.New(&buf)}
			s := &session{cmd: failingReplies{}}
			got := "submit not called"
			submit := func(ctx context.Context, cmd contracts.Command) (world.Result, error) {
				got = logging.RequestID(ctx)
				return ackSubmit(ctx, cmd)
			}
			ack := &fakeAck{}
			for _, body := range []string{
				`{"command":"set_speed","correlation_id":"` + corrA + `","multiplier":5}`, // reply fails
				`{not json`, // dropped
			} {
				d := amqp.Delivery{Acknowledger: ack, CorrelationId: corrA, ReplyTo: "r", Headers: tc.headers, Body: []byte(body)}
				if err := handle(context.Background(), c, s, d, submit); err != nil {
					t.Fatal(err)
				}
			}
			if got != tc.want || len(ack.acks) != 1 || len(ack.nacks) != 1 {
				t.Fatalf("submit saw id %q, want %q; acks %v nacks %v", got, tc.want, ack.acks, ack.nacks)
			}
			lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
			if len(lines) != 2 {
				t.Fatalf("want reply-failure and dropped lines, got %s", buf.String())
			}
			for _, l := range lines {
				if want := `"request_id":"` + tc.want + `"`; strings.Contains(l, `"request_id"`) != (tc.want != "") ||
					(tc.want != "" && !strings.Contains(l, want)) {
					t.Errorf("line %s, want request id %q", l, tc.want)
				}
			}
		})
	}
}

func TestConsumerNacksRequeueWhenSubmitFails(t *testing.T) {
	d := &fakeDialer{}
	fs := newFakeSession()
	d.push(fs)
	c, _ := testConn(t, d)
	stopped := errors.New("engine stopped")
	done := make(chan error, 1)
	go func() {
		done <- Consume(context.Background(), c, "q", func(context.Context, contracts.Command) (world.Result, error) {
			return world.Result{}, stopped
		})
	}()
	ack := &fakeAck{}
	fs.ch.deliveries <- amqp.Delivery{Acknowledger: ack, DeliveryTag: 9, CorrelationId: corrA, ReplyTo: "r",
		Body: []byte(`{"command":"pause","correlation_id":"` + corrA + `"}`)}
	select {
	case err := <-done:
		if !errors.Is(err, stopped) {
			t.Fatalf("Consume returned %v, want submit error", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Consume did not stop after submit error")
	}
	if requeue, ok := ack.nacks[9]; !ok || !requeue {
		t.Fatalf("nacks %v, want tag 9 requeued", ack.nacks)
	}
	if len(fs.ch.published()) != 0 {
		t.Fatal("reply published for a failed submit")
	}
}

func TestConsumerResumesAfterReconnect(t *testing.T) {
	d := &fakeDialer{}
	first, second := newFakeSession(), newFakeSession()
	d.push(first)
	c, buf := testConn(t, d)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = Consume(ctx, c, "q", ackSubmit) }()
	waitFor(t, "first queue declare", func() bool {
		first.ch.mu.Lock()
		defer first.ch.mu.Unlock()
		return len(first.ch.queues) == 1
	})
	d.push(second)
	first.drop()
	close(first.ch.deliveries)
	ack := &fakeAck{}
	second.ch.deliveries <- amqp.Delivery{Acknowledger: ack, DeliveryTag: 1, CorrelationId: corrA, ReplyTo: "r",
		Body: []byte(`{"command":"set_speed","correlation_id":"` + corrA + `","multiplier":2}`)}
	waitFor(t, "reply on the new channel", func() bool { return len(second.ch.published()) == 1 })
	if !strings.Contains(buf.String(), "reconnected") {
		t.Errorf("log lacks reconnected: %s", buf.String())
	}
}

func TestPublisherDropsWhileDisconnected(t *testing.T) {
	d := &fakeDialer{}
	c, buf := testConn(t, d)
	p := NewPublisher(c, "ex")
	t.Cleanup(p.Close)
	for range 3 {
		if err := p.Publish("delta", []byte(`{}`)); !errors.Is(err, ErrDisconnected) {
			t.Fatalf("Publish = %v, want ErrDisconnected", err)
		}
	}
	if n := strings.Count(buf.String(), "events dropped, broker disconnected"); n != 1 {
		t.Fatalf("drop logged %d times, want once: %s", n, buf.String())
	}

	fs := newFakeSession()
	d.push(fs)
	waitFor(t, "connection", func() bool { return p.Publish("delta", []byte(`{"a":1}`)) == nil })
	if err := p.Publish("snapshot", []byte(`{"b":2}`)); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	waitFor(t, "two publishes", func() bool { return len(fs.ch.published()) == 2 })
	if got := fs.ch.exchanges; len(got) != 1 || got[0] != "ex/topic/true" {
		t.Errorf("exchange declares %v, want one durable topic ex", got)
	}
	pubs := fs.ch.published()
	if pubs[0].key != "delta" || pubs[1].key != "snapshot" || pubs[0].exchange != "ex" ||
		pubs[0].msg.ContentType != "application/json" {
		t.Fatalf("published %+v", pubs)
	}
	waitFor(t, "resume log", func() bool { return strings.Contains(buf.String(), "events publishing resumed") })

	fs.drop()
	waitFor(t, "disconnect", func() bool { return errors.Is(p.Publish("delta", nil), ErrDisconnected) })
	if n := strings.Count(buf.String(), "events dropped, broker disconnected"); n != 2 {
		t.Fatalf("second outage logged %d drops total, want 2: %s", n, buf.String())
	}
}

// TestPublishNeverBlocksEngine: a broker write that hangs (amqp091 ignores the ctx deadline on a
// blocked socket) must not hold the engine-side Publish; overflow is dropped and logged once.
func TestPublishNeverBlocksEngine(t *testing.T) {
	d := &fakeDialer{}
	fs := newFakeSession()
	fs.ch.block = make(chan struct{})
	d.push(fs)
	c, buf := testConn(t, d)
	p := NewPublisher(c, "ex")
	t.Cleanup(func() { close(fs.ch.block); p.Close() })
	waitFor(t, "connection", func() bool { _, err := c.Channel(); return err == nil })

	start := time.Now()
	var dropped int
	for range 3 * publishQueueSize {
		if err := p.Publish("delta", []byte(`{}`)); errors.Is(err, ErrDropped) {
			dropped++
		}
	}
	if el := time.Since(start); el > 500*time.Millisecond {
		t.Fatalf("Publish calls took %v with a stuck broker write", el)
	}
	if dropped == 0 {
		t.Fatal("no event dropped although the queue overflowed")
	}
	if n := strings.Count(buf.String(), "events dropped"); n != 1 {
		t.Fatalf("drop logged %d times, want once: %s", n, buf.String())
	}
}

func TestPublisherTreatsBlockedAsDisconnected(t *testing.T) {
	d := &fakeDialer{}
	fs := newFakeSession()
	fs.sess.blocked.Store(true)
	d.push(fs)
	c, buf := testConn(t, d)
	p := NewPublisher(c, "ex")
	t.Cleanup(p.Close)
	waitFor(t, "connection", func() bool { _, err := c.Channel(); return err == nil })
	if err := p.Publish("delta", []byte(`{}`)); !errors.Is(err, ErrDisconnected) {
		t.Fatalf("Publish while blocked = %v, want ErrDisconnected", err)
	}
	if !strings.Contains(buf.String(), "events dropped") {
		t.Fatalf("no drop log: %s", buf.String())
	}
	fs.sess.blocked.Store(false)
	waitFor(t, "publish after unblock", func() bool {
		_ = p.Publish("delta", []byte(`{}`))
		return len(fs.ch.published()) > 0
	})
}

func TestConsumerSkipsReplyWhileBlocked(t *testing.T) {
	d := &fakeDialer{}
	fs := newFakeSession()
	fs.sess.blocked.Store(true)
	fs.ch.block = make(chan struct{})
	defer close(fs.ch.block)
	d.push(fs)
	c, _ := testConn(t, d)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = Consume(ctx, c, "q", ackSubmit) }()
	ack := &fakeAck{}
	fs.ch.deliveries <- amqp.Delivery{Acknowledger: ack, DeliveryTag: 1, CorrelationId: corrA, ReplyTo: "r",
		Body: []byte(`{"command":"set_speed","correlation_id":"` + corrA + `","multiplier":2}`)}
	waitFor(t, "ack while blocked", func() bool {
		ack.mu.Lock()
		defer ack.mu.Unlock()
		return len(ack.acks) == 1
	})
}

// TestBackoffKeepsGrowingOnShortSessions: a session that dies right after dialing (e.g.
// ACCESS_REFUSED on declare) must back off, not spin.
func TestBackoffKeepsGrowingOnShortSessions(t *testing.T) {
	var mu sync.Mutex
	dials := 0
	dial := func() (*session, error) {
		mu.Lock()
		dials++
		mu.Unlock()
		fs := newFakeSession()
		fs.drop()
		return fs.session(), nil
	}
	c := newConn(dial, slog.New(slog.DiscardHandler), 10*time.Millisecond, 80*time.Millisecond)
	time.Sleep(300 * time.Millisecond)
	c.Close()
	mu.Lock()
	defer mu.Unlock()
	// 10+20+40+80+80+80 ms of backoff fit ~6-7 dials in 300 ms; a reset backoff would allow ~30.
	if dials > 9 {
		t.Fatalf("%d dials in 300 ms, backoff not growing", dials)
	}
}

func TestWatchCallsOnConnectPerConnection(t *testing.T) {
	d := &fakeDialer{}
	first, second := newFakeSession(), newFakeSession()
	d.push(first)
	c, _ := testConn(t, d)
	p := NewPublisher(c, "ex")
	t.Cleanup(p.Close)
	var mu sync.Mutex
	calls := 0
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go p.Watch(ctx, func() { mu.Lock(); calls++; mu.Unlock() })
	count := func() int { mu.Lock(); defer mu.Unlock(); return calls }
	waitFor(t, "first connect hook", func() bool { return count() == 1 })
	d.push(second)
	first.drop()
	waitFor(t, "reconnect hook", func() bool { return count() == 2 })
}

// TestPublisherCloseBoundedWhileWriteStuck: shutdown must not wait forever on a publish stuck in
// a blocked socket write.
func TestPublisherCloseBoundedWhileWriteStuck(t *testing.T) {
	d := &fakeDialer{}
	fs := newFakeSession()
	fs.ch.block = make(chan struct{})
	defer close(fs.ch.block)
	d.push(fs)
	c, buf := testConn(t, d)
	p := NewPublisher(c, "ex")
	p.closeTimeout = 50 * time.Millisecond
	waitFor(t, "connection", func() bool { _, err := c.Channel(); return err == nil })
	if err := p.Publish("delta", []byte(`{}`)); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	start := time.Now()
	p.Close()
	if el := time.Since(start); el > time.Second {
		t.Fatalf("Close took %v with a stuck publish", el)
	}
	if !strings.Contains(buf.String(), "publisher did not stop") {
		t.Fatalf("no stuck-publisher log: %s", buf.String())
	}
}

// TestResyncSnapshotAfterDrops: once publishing resumes after drops on the same connection
// (overflow, broker unblocked), the connect hook is called again so consumers resync.
func TestResyncSnapshotAfterDrops(t *testing.T) {
	d := &fakeDialer{}
	fs := newFakeSession()
	fs.ch.block = make(chan struct{})
	d.push(fs)
	c, _ := testConn(t, d)
	p := NewPublisher(c, "ex")
	t.Cleanup(p.Close)
	var mu sync.Mutex
	calls := 0
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go p.Watch(ctx, func() { mu.Lock(); calls++; mu.Unlock() })
	count := func() int { mu.Lock(); defer mu.Unlock(); return calls }
	waitFor(t, "connect hook", func() bool { return count() == 1 })
	for range 2 * publishQueueSize {
		_ = p.Publish("delta", []byte(`{}`))
	}
	close(fs.ch.block)
	waitFor(t, "resync hook after drops", func() bool { return count() == 2 })
	time.Sleep(20 * time.Millisecond)
	if n := count(); n != 2 {
		t.Fatalf("hook called %d times, want connect + one resync", n)
	}
}
