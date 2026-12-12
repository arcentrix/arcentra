// Copyright 2026 Arcentra Authors.
// SPDX-License-Identifier: Apache-2.0

package executor

import (
	"context"
	"testing"
	"time"

	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
	"github.com/bytedance/sonic"
)

func TestNATSPublisherPublishesEventWithIDKey(t *testing.T) {
	conf := startTestNATSServer(t).config()
	pub, err := NewNATSPublisher(conf, "event-test", "EVENT_PIPELINE")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pub.Close() }()
	consumer := newTestNATSConsumer(t, conf, "EVENT_PIPELINE")
	if err := pub.Publish(context.Background(), map[string]any{"id": "event-1", "type": "pipeline.started"}); err != nil {
		t.Fatal(err)
	}
	msg := readTestNATSMessage(t, consumer, 5*time.Second)
	var got map[string]any
	if err := sonic.Unmarshal(msg.Value, &got); err != nil {
		t.Fatal(err)
	}
	if msg.Key != "event-1" || msg.Topic != "EVENT_PIPELINE" || got["type"] != "pipeline.started" {
		t.Fatalf("unexpected event: key=%q topic=%q payload=%v", msg.Key, msg.Topic, got)
	}
}

func TestNATSTopicPublisherRoutesByResolver(t *testing.T) {
	conf := startTestNATSServer(t).config()
	pub, err := NewNATSTopicPublisher(conf, "event-test", func(event map[string]any) string {
		kind, _ := event["type"].(string)
		if kind == "" {
			return ""
		}
		return "EVENT_" + kind
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pub.Close() }()
	consumer := newTestNATSConsumer(t, conf, "EVENT_JOB")
	if err := pub.Publish(context.Background(), map[string]any{"id": "event-2", "subject": "job-1", "type": "JOB"}); err != nil {
		t.Fatal(err)
	}
	if err := pub.Publish(context.Background(), map[string]any{"id": "event-3"}); err == nil {
		t.Fatal("event without topic must be rejected")
	}
	msg := readTestNATSMessage(t, consumer, 5*time.Second)
	if msg.Key != "job-1" || msg.Topic != "EVENT_JOB" {
		t.Fatalf("subject must be the ordering key: key=%q topic=%q", msg.Key, msg.Topic)
	}
}

func TestNATSPublishersValidateArguments(t *testing.T) {
	if _, err := NewNATSPublisher(mqnats.Config{URL: "nats://127.0.0.1:1"}, "x", ""); err == nil {
		t.Fatal("empty topic must be rejected")
	}
	if _, err := NewNATSTopicPublisher(mqnats.Config{URL: "nats://127.0.0.1:1"}, "x", nil); err == nil {
		t.Fatal("nil resolver must be rejected")
	}
	var pub *NATSPublisher
	if err := pub.Publish(context.Background(), map[string]any{}); err == nil {
		t.Fatal("nil publisher must reject publish")
	}
}
