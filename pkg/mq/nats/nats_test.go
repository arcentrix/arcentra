// Copyright 2026 Arcentra Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package nats

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
)

func startTestServer(t *testing.T) Config {
	t.Helper()
	opts := &server.Options{
		Host:      "127.0.0.1",
		Port:      -1,
		JetStream: true,
		StoreDir:  t.TempDir(),
		NoLog:     true,
		NoSigs:    true,
	}
	srv, err := server.NewServer(opts)
	if err != nil {
		t.Fatalf("create nats server: %v", err)
	}
	srv.Start()
	if !srv.ReadyForConnections(10 * time.Second) {
		t.Fatal("nats server not ready")
	}
	t.Cleanup(srv.Shutdown)
	return Config{URL: srv.ClientURL(), Stream: StreamConfig{Name: "TEST", SubjectPrefix: "test", Storage: "memory"}}
}

func mustProducer(t *testing.T, conf Config) *Producer {
	t.Helper()
	p, err := NewProducer(conf, "test-producer")
	if err != nil {
		t.Fatalf("new producer: %v", err)
	}
	t.Cleanup(p.Close)
	return p
}

func mustConsumer(t *testing.T, conf Config, topics []string, opts ...ConsumerOption) *Consumer {
	t.Helper()
	c, err := NewConsumer(conf, "test-consumer", opts...)
	if err != nil {
		t.Fatalf("new consumer: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := c.Subscribe(topics); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	return c
}

func readOne(t *testing.T, c *Consumer, wait time.Duration) *Message {
	t.Helper()
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		msg, err := c.ReadMessage(200 * time.Millisecond)
		if errors.Is(err, ErrTimeout) {
			continue
		}
		if err != nil {
			t.Fatalf("read message: %v", err)
		}
		return msg
	}
	t.Fatal("timed out waiting for message")
	return nil
}

func expectNone(t *testing.T, c *Consumer, wait time.Duration) {
	t.Helper()
	msg, err := c.ReadMessage(wait)
	if err == nil {
		t.Fatalf("unexpected message %q", msg.Value)
	}
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("read message: %v", err)
	}
}

func TestPublishConsumeKeepsKeyHeadersAndTopic(t *testing.T) {
	conf := startTestServer(t)
	p := mustProducer(t, conf)
	if err := p.Publish(context.Background(), "BUILD_LOGS", "step-1", []byte("hello"), map[string]string{"priority": "1"}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	c := mustConsumer(t, conf, []string{"BUILD_LOGS"}, WithConsumerGroupID("logs"), WithConsumerEnableAutoCommit(false))
	msg := readOne(t, c, 5*time.Second)
	if string(msg.Value) != "hello" || msg.Key != "step-1" || msg.Topic != "BUILD_LOGS" || msg.Headers["priority"] != "1" {
		t.Fatalf("unexpected message: %+v", msg)
	}
	if msg.Sequence == 0 {
		t.Fatal("stream sequence is required for deduplication")
	}
	if _, ok := msg.Headers[HeaderKey]; ok {
		t.Fatal("internal headers must not leak to callers")
	}
	if err := c.CommitMessage(msg); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

func TestGroupMembersShareMessages(t *testing.T) {
	conf := startTestServer(t)
	p := mustProducer(t, conf)
	a := mustConsumer(t, conf, []string{"jobs"}, WithConsumerGroupID("workers"))
	b := mustConsumer(t, conf, []string{"jobs"}, WithConsumerGroupID("workers"))
	for i := 0; i < 10; i++ {
		if err := p.Publish(context.Background(), "jobs", "", []byte(fmt.Sprint(i)), nil); err != nil {
			t.Fatalf("publish: %v", err)
		}
	}
	seen := map[string]int{}
	for len(seen) < 10 {
		for _, c := range []*Consumer{a, b} {
			msg, err := c.ReadMessage(100 * time.Millisecond)
			if errors.Is(err, ErrTimeout) {
				continue
			}
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			seen[string(msg.Value)]++
		}
	}
	for value, count := range seen {
		if count != 1 {
			t.Fatalf("message %s delivered %d times inside one group", value, count)
		}
	}
}

func TestUncommittedMessageIsRedeliveredAfterClose(t *testing.T) {
	conf := startTestServer(t)
	p := mustProducer(t, conf)
	if err := p.Publish(context.Background(), "jobs", "", []byte("job"), nil); err != nil {
		t.Fatalf("publish: %v", err)
	}
	first, err := NewConsumer(conf, "first", WithConsumerGroupID("workers"), WithConsumerEnableAutoCommit(false))
	if err != nil {
		t.Fatalf("new consumer: %v", err)
	}
	if err := first.Subscribe([]string{"jobs"}); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	readOne(t, first, 5*time.Second)
	_ = first.Close()

	second := mustConsumer(t, conf, []string{"jobs"}, WithConsumerGroupID("workers"), WithConsumerEnableAutoCommit(false))
	msg := readOne(t, second, 5*time.Second)
	if string(msg.Value) != "job" {
		t.Fatalf("unexpected redelivery %q", msg.Value)
	}
	if err := second.CommitMessage(msg); err != nil {
		t.Fatalf("commit: %v", err)
	}
	expectNone(t, second, 500*time.Millisecond)
}

func TestKeepAlivePreventsRedeliveryDuringLongWork(t *testing.T) {
	conf := startTestServer(t)
	p := mustProducer(t, conf)
	if err := p.Publish(context.Background(), "jobs", "", []byte("long"), nil); err != nil {
		t.Fatalf("publish: %v", err)
	}
	opts := []ConsumerOption{WithConsumerGroupID("workers"), WithConsumerEnableAutoCommit(false), WithConsumerAckWait(time.Second)}
	worker := mustConsumer(t, conf, []string{"jobs"}, opts...)
	other := mustConsumer(t, conf, []string{"jobs"}, opts...)
	msg := readOne(t, worker, 5*time.Second)
	// 处理时间远超确认超时，同组的另一个实例不应拿到同一条消息
	expectNone(t, other, 3*time.Second)
	if err := worker.CommitMessage(msg); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

func TestLatestWithoutGroupFansOutNewMessagesOnly(t *testing.T) {
	conf := startTestServer(t)
	p := mustProducer(t, conf)
	if err := p.Publish(context.Background(), "EVENT_PIPELINE", "", []byte("old"), nil); err != nil {
		t.Fatalf("publish: %v", err)
	}
	a := mustConsumer(t, conf, []string{"EVENT_PIPELINE"}, WithConsumerAutoOffsetReset(OffsetLatest))
	b := mustConsumer(t, conf, []string{"EVENT_PIPELINE"}, WithConsumerAutoOffsetReset(OffsetLatest))
	if err := p.Publish(context.Background(), "EVENT_PIPELINE", "", []byte("new"), nil); err != nil {
		t.Fatalf("publish: %v", err)
	}
	for _, c := range []*Consumer{a, b} {
		if msg := readOne(t, c, 5*time.Second); string(msg.Value) != "new" {
			t.Fatalf("expected only new message, got %q", msg.Value)
		}
	}
}

func TestMultipleTopicsAndSubjectSanitizing(t *testing.T) {
	conf := startTestServer(t)
	if got := conf.Subject("a b*c..d>"); got != "test.a_b_c.d_" {
		t.Fatalf("unexpected subject %q", got)
	}
	p := mustProducer(t, conf)
	c := mustConsumer(t, conf, []string{"Q_NORMAL", "Q_PRIORITY_HIGH"}, WithConsumerGroupID("q"))
	for _, topic := range []string{"Q_NORMAL", "Q_PRIORITY_HIGH", "OTHER"} {
		if err := p.Publish(context.Background(), topic, "", []byte(topic), nil); err != nil {
			t.Fatalf("publish: %v", err)
		}
	}
	got := map[string]bool{}
	for i := 0; i < 2; i++ {
		got[string(readOne(t, c, 5*time.Second).Value)] = true
	}
	if !got["Q_NORMAL"] || !got["Q_PRIORITY_HIGH"] {
		t.Fatalf("missing topic messages: %v", got)
	}
	expectNone(t, c, 300*time.Millisecond)
}

func TestConfigValidation(t *testing.T) {
	if _, err := NewProducer(Config{}, "x"); err == nil {
		t.Fatal("empty url must be rejected")
	}
	if _, err := NewConsumer(Config{URL: "nats://127.0.0.1:1"}, "x", WithConsumerAutoOffsetReset("middle")); err == nil {
		t.Fatal("unknown offset reset must be rejected")
	}
	var conf Config
	conf.Normalize()
	if conf.Stream.Name != DefaultStreamName || conf.Stream.SubjectPrefix != DefaultSubjectPrefix || conf.Stream.MaxAgeHours != DefaultMaxAgeHours {
		t.Fatalf("unexpected defaults: %+v", conf.Stream)
	}
	if conf.Enabled() {
		t.Fatal("empty url must be disabled")
	}
}

func TestStreamIsRecreatedAfterDeletion(t *testing.T) {
	conf := startTestServer(t)
	p := mustProducer(t, conf)
	c := mustConsumer(t, conf, []string{"jobs"}, WithConsumerGroupID("workers"))
	if err := p.js.DeleteStream(context.Background(), conf.Stream.Name); err != nil {
		t.Fatalf("delete stream: %v", err)
	}
	if err := p.Publish(context.Background(), "jobs", "", []byte("after"), nil); err != nil {
		t.Fatalf("publish after stream deletion: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		msg, err := c.ReadMessage(200 * time.Millisecond)
		if err == nil {
			if string(msg.Value) != "after" {
				t.Fatalf("unexpected message %q", msg.Value)
			}
			return
		}
	}
	t.Fatal("consumer did not recover after stream deletion")
}
