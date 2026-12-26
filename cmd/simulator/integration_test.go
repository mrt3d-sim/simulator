//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/mrt3d-sim/simulator/internal/schema"
	"github.com/mrt3d-sim/simulator/internal/testenv"
)

// Integration tests against a broker of their own, named by SIM_TEST_AMQP_URL; AMQP_URL of the shell does not count,
// because it may be the one of the local stack.

func brokerURL(t *testing.T) string {
	t.Helper()
	u := os.Getenv("SIM_TEST_AMQP_URL")
	if u == "" {
		t.Skip("SIM_TEST_AMQP_URL not set")
	}
	return u
}

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type sim struct {
	url, exchange, queue string
	log                  *lockedBuf
	exited               chan int
}

func (s *sim) alive() bool {
	select {
	case <-s.exited:
		return false
	default:
		return true
	}
}

func uniqueName(t *testing.T, kind string) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	name := strings.NewReplacer("/", ".", " ", "_").Replace(t.Name())
	return fmt.Sprintf("it.%s.%s.%s", name, kind, hex.EncodeToString(b))
}

// startSim runs the full main in AMQP mode in-process with test-unique exchange and queue names.
func startSim(t *testing.T, extra map[string]string) *sim {
	t.Helper()
	s := &sim{
		url: brokerURL(t), exchange: uniqueName(t, "events"), queue: uniqueName(t, "commands"),
		log: &lockedBuf{}, exited: make(chan int, 1),
	}
	e := map[string]string{
		"AMQP_URL": s.url, "EVENTS_EXCHANGE": s.exchange, "COMMAND_QUEUE": s.queue,
		"HEALTH_ADDR": "127.0.0.1:0", "SIM_START_TIME": "07:00:00",
	}
	for k, v := range extra {
		e[k] = v
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { s.exited <- run(ctx, nil, env(e), s.log, &bytes.Buffer{}) }()
	t.Cleanup(func() {
		cancel()
		select {
		case code := <-s.exited:
			if code != 0 {
				t.Errorf("simulator exit %d: %s", code, s.log.String())
			}
		case <-time.After(10 * time.Second):
			t.Error("simulator did not stop")
		}
		if strings.Contains(s.url, "@") && strings.Contains(s.log.String(), s.url) { // without a login there is nothing to hide
			t.Error("simulator log contains the broker login")
		}
		if c, err := amqp.Dial(s.url); err == nil {
			if ch, err := c.Channel(); err == nil {
				_, _ = ch.QueueDelete(s.queue, false, false, false)
				_ = ch.ExchangeDelete(s.exchange, false, false)
			}
			_ = c.Close()
		}
	})
	return s
}

type received struct {
	at   time.Time
	key  string
	body []byte
}

// client is the test's own broker connection: an event subscription and a reply queue.
type client struct {
	t       *testing.T
	ch      *amqp.Channel
	events  <-chan amqp.Delivery
	replyQ  string
	replies <-chan amqp.Delivery
}

func dialClient(t *testing.T, s *sim, keys ...string) *client {
	t.Helper()
	conn, err := amqp.Dial(s.url)
	if err != nil {
		t.Fatalf("dial broker: %v", redact(err.Error(), s.url))
	}
	t.Cleanup(func() { _ = conn.Close() })
	ch, err := conn.Channel()
	if err != nil {
		t.Fatalf("channel: %v", err)
	}
	c := &client{t: t, ch: ch}
	if err := ch.ExchangeDeclare(s.exchange, "topic", true, false, false, false, nil); err != nil {
		t.Fatalf("declare exchange: %v", err)
	}
	if _, err := ch.QueueDeclare(s.queue, true, false, false, false, nil); err != nil {
		t.Fatalf("declare command queue: %v", err)
	}
	evq, err := ch.QueueDeclare("", false, true, true, false, nil)
	if err != nil {
		t.Fatalf("declare event queue: %v", err)
	}
	for _, k := range keys {
		if err := ch.QueueBind(evq.Name, k, s.exchange, false, nil); err != nil {
			t.Fatalf("bind %s: %v", k, err)
		}
	}
	if c.events, err = ch.Consume(evq.Name, "", true, true, false, false, nil); err != nil {
		t.Fatalf("consume events: %v", err)
	}
	rq, err := ch.QueueDeclare("", false, true, true, false, nil)
	if err != nil {
		t.Fatalf("declare reply queue: %v", err)
	}
	c.replyQ = rq.Name
	if c.replies, err = ch.Consume(rq.Name, "", true, true, false, false, nil); err != nil {
		t.Fatalf("consume replies: %v", err)
	}
	return c
}

func redact(msg, url string) string { return strings.ReplaceAll(msg, url, "<AMQP_URL>") }

func (c *client) next(timeout time.Duration) (received, bool) {
	select {
	case d, ok := <-c.events:
		if !ok {
			return received{}, false
		}
		return received{time.Now(), d.RoutingKey, d.Body}, true
	case <-time.After(timeout):
		return received{}, false
	}
}

func (c *client) collect(d time.Duration) []received {
	var out []received
	end := time.Now().Add(d)
	for {
		left := time.Until(end)
		if left <= 0 {
			return out
		}
		r, ok := c.next(left)
		if !ok {
			return out
		}
		out = append(out, r)
	}
}

// waitFirst blocks until the simulator has published at least one event through the broker.
func (c *client) waitFirst() received {
	c.t.Helper()
	r, ok := c.next(15 * time.Second)
	if !ok {
		c.t.Fatal("no event within 15 s")
	}
	return r
}

func newCorr() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func (c *client) send(s *sim, corr, body string) time.Time {
	c.t.Helper()
	at := time.Now()
	err := c.ch.PublishWithContext(context.Background(), "", s.queue, false, false, amqp.Publishing{
		ContentType: "application/json", CorrelationId: corr, ReplyTo: c.replyQ, Body: []byte(body),
	})
	if err != nil {
		c.t.Fatalf("publish command: %v", err)
	}
	return at
}

func (c *client) reply(timeout time.Duration) (amqp.Delivery, bool) {
	select {
	case d := <-c.replies:
		return d, true
	case <-time.After(timeout):
		return amqp.Delivery{}, false
	}
}

func seqOf(t *testing.T, body []byte) int64 {
	t.Helper()
	var h struct {
		Seq *int64 `json:"seq"`
	}
	if err := json.Unmarshal(body, &h); err != nil || h.Seq == nil {
		t.Fatalf("event without seq: %s", body)
	}
	return *h.Seq
}

func validator(t *testing.T) *schema.Validator {
	t.Helper()
	v, err := schema.Load(testenv.ContractsDir(t))
	if err != nil {
		t.Fatalf("schema.Load: %v", err)
	}
	return v
}

func TestSIM20_OneDeltaPerTick(t *testing.T) {
	s := startSim(t, nil)
	c := dialClient(t, s, "delta")
	v := validator(t)
	c.waitFirst()
	// Opened right after a delta, a 5.5 s window holds exactly the next 5 ticks at 1x.
	got := c.collect(5500 * time.Millisecond)
	if n := len(got); n != 5 {
		t.Fatalf("%d deltas in 5.5 s after a delta at 1x, want exactly 5", n)
	}
	prev := int64(-1)
	for _, r := range got {
		if r.key != "delta" {
			t.Fatalf("routing key %q", r.key)
		}
		if err := v.Event(r.body); err != nil {
			t.Fatalf("delta invalid: %v", err)
		}
		seq := seqOf(t, r.body)
		if prev >= 0 && seq != prev+1 {
			t.Fatalf("seq %d after %d, want consecutive", seq, prev)
		}
		prev = seq
	}
	t.Logf("SIM-20: %d deltas in 5.5 s, seq %d..%d", len(got), seqOf(t, got[0].body), prev)
}

func TestSIM21_SnapshotsEvery5s(t *testing.T) {
	for _, mult := range []string{"1", "60"} {
		t.Run("x"+mult, func(t *testing.T) {
			t.Parallel()
			s := startSim(t, map[string]string{"SIM_MULTIPLIER": mult})
			c := dialClient(t, s, "snapshot")
			v := validator(t)
			got := c.collect(16 * time.Second)
			if len(got) < 3 {
				t.Fatalf("%d snapshots in 16 s, want >= 3", len(got))
			}
			var gaps []string
			for i, r := range got {
				if err := v.Event(r.body); err != nil {
					t.Fatalf("snapshot invalid: %v", err)
				}
				if !bytes.Contains(r.body, []byte(`"history":{`)) {
					t.Fatalf("no history for the api (SIM-31): %.200s", r.body)
				}
				if i == 0 {
					continue
				}
				gap := r.at.Sub(got[i-1].at)
				gaps = append(gaps, gap.Round(time.Millisecond).String())
				if gap < 4500*time.Millisecond || gap > 5500*time.Millisecond {
					t.Errorf("snapshot gap %v, want 5 s ± 0.5 s", gap)
				}
			}
			t.Logf("SIM-21 %sx: %d snapshots, gaps %s", mult, len(got), strings.Join(gaps, " "))
		})
	}
}

func firstFacility(t *testing.T) string {
	t.Helper()
	w, err := buildWorld(options{seed: 42, dayType: "weekday", start: 7 * 3600, multiplier: 1})
	if err != nil {
		t.Fatalf("buildWorld: %v", err)
	}
	fs := w.Snapshot().Facilities
	if len(fs) == 0 {
		t.Fatal("no facilities")
	}
	return string(fs[0].Id)
}

func TestSIM22_EachCommandOneReply(t *testing.T) {
	s := startSim(t, nil)
	c := dialClient(t, s, "delta")
	v := validator(t)
	c.waitFirst()
	fac := firstFacility(t)

	var incidentID string
	cases := []struct {
		name, body, status, reason string
	}{
		{"set_speed", `"multiplier":2`, "ack", ""},
		{"pause", ``, "ack", ""},
		{"resume", ``, "ack", ""},
		{"jump", `"time":"08:00:00"`, "ack", ""},
		{"set_day_type", `"day_type":"weekend_holiday"`, "ack", ""},
		{"inject_incident", `"incident":{"type":"facility_out_of_service","facility_id":"` + fac + `"}`, "ack", ""},
		{"clear_incident", "", "ack", ""},
		{"reset", `"seed":1,"day_type":"weekday","time":"06:00:00","multiplier":1`, "ack", ""},
		{"return_to_realtime", ``, "ack", ""},
		{"return_to_realtime", ``, "ack", ""},
		{"set_speed", `"multiplier":99`, "reject", "speed_out_of_range"},
	}
	for _, tc := range cases {
		corr := newCorr()
		fields := tc.body
		if tc.name == "clear_incident" {
			fields = `"incident_id":"` + incidentID + `"`
		}
		if fields != "" {
			fields = "," + fields
		}
		c.send(s, corr, `{"command":"`+tc.name+`","correlation_id":"`+corr+`"`+fields+`}`)
		d, ok := c.reply(2 * time.Second)
		if !ok {
			t.Fatalf("%s: no reply within 2 s", tc.name)
		}
		if d.CorrelationId != corr {
			t.Fatalf("%s: reply correlation id %q, want %q", tc.name, d.CorrelationId, corr)
		}
		if d.ContentType != "application/json" {
			t.Errorf("%s: content type %q", tc.name, d.ContentType)
		}
		if err := v.Reply(d.Body); err != nil {
			t.Fatalf("%s: reply invalid: %v: %s", tc.name, err, d.Body)
		}
		var r struct {
			Status, Reason, Command string
			IncidentID              string `json:"incident_id"`
		}
		_ = json.Unmarshal(d.Body, &r)
		var cr struct {
			CorrelationID string `json:"correlation_id"`
		}
		_ = json.Unmarshal(d.Body, &cr)
		if r.Status != tc.status || r.Reason != tc.reason || r.Command != tc.name || cr.CorrelationID != corr {
			t.Fatalf("%s: reply %s, want status %s reason %q", tc.name, d.Body, tc.status, tc.reason)
		}
		if tc.name == "inject_incident" {
			incidentID = r.IncidentID
		}
		t.Logf("SIM-22 %s -> %s", tc.name, d.Body)
	}
	if d, ok := c.reply(time.Second); ok {
		t.Fatalf("extra reply: %s", d.Body)
	}
}

// TestRequestIDLogged (decision 195): the AMQP header X-Request-ID of a command is on its log line;
// a command without it, or with an invalid one, works and logs no request_id.
func TestRequestIDLogged(t *testing.T) {
	s := startSim(t, nil)
	c := dialClient(t, s, "delta")
	c.waitFirst()
	for _, h := range []amqp.Table{{"X-Request-ID": "req-it-1"}, nil, {"X-Request-ID": "not valid"}} {
		corr := newCorr()
		err := c.ch.PublishWithContext(context.Background(), "", s.queue, false, false, amqp.Publishing{
			Headers: h, ContentType: "application/json", CorrelationId: corr, ReplyTo: c.replyQ,
			Body: []byte(`{"command":"pause","correlation_id":"` + corr + `"}`),
		})
		if err != nil {
			t.Fatalf("publish command: %v", err)
		}
		if d, ok := c.reply(2 * time.Second); !ok || !strings.Contains(string(d.Body), `"status":"ack"`) {
			t.Fatalf("headers %v: reply %s", h, d.Body)
		}
	}
	var ids []any
	for line := range strings.Lines(s.log.String()) {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if m["msg"] == "command accepted" {
			ids = append(ids, m["request_id"])
		}
	}
	if !slices.Equal(ids, []any{"req-it-1", nil, nil}) {
		t.Fatalf("request ids of accepted commands %v, want only the first", ids)
	}
}

func TestNFR08_ReplyP95(t *testing.T) {
	s := startSim(t, nil)
	c := dialClient(t, s)
	time.Sleep(500 * time.Millisecond)
	lat := make([]time.Duration, 0, 100)
	for i := range 100 {
		corr := newCorr()
		at := c.send(s, corr, fmt.Sprintf(`{"command":"set_speed","correlation_id":"%s","multiplier":1}`, corr))
		d, ok := c.reply(5 * time.Second)
		if !ok || d.CorrelationId != corr {
			t.Fatalf("command %d: no matching reply", i)
		}
		lat = append(lat, time.Since(at))
	}
	slices.Sort(lat)
	p95 := lat[94]
	t.Logf("NFR-08: 100 set_speed, p50 %v p95 %v max %v", lat[49], p95, lat[99])
	if p95 >= time.Second {
		t.Fatalf("p95 %v, want < 1 s", p95)
	}
}

func TestNFR07_InjectVisibleFast(t *testing.T) {
	s := startSim(t, nil)
	c := dialClient(t, s, "delta")
	c.waitFirst()
	fac := firstFacility(t)
	corr := newCorr()
	sent := c.send(s, corr, `{"command":"inject_incident","correlation_id":"`+corr+
		`","incident":{"type":"facility_out_of_service","facility_id":"`+fac+`"}}`)
	for {
		r, ok := c.next(2 * time.Second)
		if !ok {
			t.Fatal("no out_of_service delta within 2 s")
		}
		var d struct {
			Facilities []struct{ ID, Status string } `json:"facilities"`
		}
		_ = json.Unmarshal(r.body, &d)
		for _, f := range d.Facilities {
			if f.ID == fac && f.Status == "out_of_service" {
				lat := r.at.Sub(sent)
				t.Logf("NFR-07: %s out_of_service delta %v after send", fac, lat)
				if lat >= 500*time.Millisecond {
					t.Fatalf("latency %v, want < 500 ms", lat)
				}
				return
			}
		}
	}
}

func TestBrokerRestart(t *testing.T) {
	container := os.Getenv("SIM_TEST_BROKER_RESTART")
	if container == "" {
		t.Skip("SIM_TEST_BROKER_RESTART not set")
	}
	if container == "1" { // the old switch; docker would take it as the start of an id
		t.Fatal("SIM_TEST_BROKER_RESTART names the container of SIM_TEST_AMQP_URL")
	}
	s := startSim(t, nil)
	c := dialClient(t, s, "delta")
	c.waitFirst()
	before := c.collect(2 * time.Second)
	if len(before) == 0 {
		t.Fatal("no deltas before restart")
	}
	last := seqOf(t, before[len(before)-1].body)

	t.Logf("restarting broker container %s after seq %d", container, last)
	if out, err := exec.Command("docker", "restart", container).CombinedOutput(); err != nil {
		t.Fatalf("docker restart: %v: %s", err, out)
	}
	restarted := time.Now()

	var c2 *client
	for c2 == nil {
		if time.Since(restarted) > 30*time.Second {
			t.Fatal("broker not reachable 30 s after restart")
		}
		if conn, err := amqp.Dial(s.url); err == nil {
			_ = conn.Close()
			c2 = dialClient(t, s, "delta")
		} else {
			time.Sleep(200 * time.Millisecond)
		}
	}
	r, ok := c2.next(15 * time.Second)
	if !ok {
		t.Fatalf("no delta within 15 s of the broker coming back; log: %s", s.log.String())
	}
	seq := seqOf(t, r.body)
	t.Logf("first delta after restart: seq %d, %v after docker restart returned", seq, r.at.Sub(restarted).Round(time.Millisecond))
	if seq <= last {
		t.Fatalf("seq %d not greater than %d", seq, last)
	}
	if !s.alive() {
		t.Fatal("simulator exited")
	}
	corr := newCorr()
	c2.send(s, corr, `{"command":"pause","correlation_id":"`+corr+`"}`)
	d, ok := c2.reply(5 * time.Second)
	if !ok || d.CorrelationId != corr {
		t.Fatalf("no command reply after reconnect; log: %s", s.log.String())
	}
	log := s.log.String()
	for _, want := range []string{"events dropped, broker disconnected", "reconnected"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q", want)
		}
	}
	t.Logf("command reply after reconnect: %s", d.Body)
	for _, line := range strings.Split(log, "\n") {
		if strings.Contains(line, "broker") || strings.Contains(line, "reconnect") || strings.Contains(line, "dropped") {
			t.Log(line)
		}
	}
}
