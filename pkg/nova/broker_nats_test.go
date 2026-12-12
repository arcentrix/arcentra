// Copyright 2025 Arcentra Authors.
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

package nova

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
)

const (
	testNATSURL     = "nats://127.0.0.1:4222"
	testTopicPrefix = "test-prefix"
)

func TestNewNATSConfig_Defaults(t *testing.T) {
	conn := mqnats.Config{URL: testNATSURL}
	config := NewNATSConfig(conn)

	if config.Conn.URL != testNATSURL {
		t.Errorf("expected Conn.URL to be '%s', got %s", testNATSURL, config.Conn.URL)
	}
	if config.DelaySlotCount != DefaultDelaySlotCount {
		t.Errorf("expected DelaySlotCount to be %d, got %d", DefaultDelaySlotCount, config.DelaySlotCount)
	}
	if config.DelaySlotDuration != DefaultDelaySlotDuration {
		t.Errorf("expected DelaySlotDuration to be %v, got %v", DefaultDelaySlotDuration, config.DelaySlotDuration)
	}
	if config.AutoCommit != DefaultAutoCommit {
		t.Errorf("expected AutoCommit to be %v, got %v", DefaultAutoCommit, config.AutoCommit)
	}
	if config.AckWait != DefaultAckWait {
		t.Errorf("expected AckWait to be %v, got %v", DefaultAckWait, config.AckWait)
	}
	if config.GroupID != "" || config.TopicPrefix != "" || config.ClientProgram != "" {
		t.Errorf("expected group, prefix and program to stay empty, got %+v", config)
	}
}

func TestNewNATSConfig_WithOptions(t *testing.T) {
	config := NewNATSConfig(mqnats.Config{URL: testNATSURL},
		WithNATSGroupID("test-group"),
		WithNATSTopicPrefix(testTopicPrefix),
		WithNATSAutoCommit(true),
		WithNATSClientProgramName("arcentra-agent"),
		WithNATSAckWait(45*time.Second),
		WithNATSDelaySlots(12, 30*time.Minute),
	)

	if config.GroupID != "test-group" {
		t.Errorf("expected GroupID to be 'test-group', got %s", config.GroupID)
	}
	if config.TopicPrefix != testTopicPrefix {
		t.Errorf("expected TopicPrefix to be '%s', got %s", testTopicPrefix, config.TopicPrefix)
	}
	if !config.AutoCommit {
		t.Errorf("expected AutoCommit to be true, got %v", config.AutoCommit)
	}
	if config.ClientProgram != "arcentra-agent" {
		t.Errorf("expected ClientProgram to be 'arcentra-agent', got %s", config.ClientProgram)
	}
	if config.AckWait != 45*time.Second {
		t.Errorf("expected AckWait to be 45s, got %v", config.AckWait)
	}
	if config.DelaySlotCount != 12 || config.DelaySlotDuration != 30*time.Minute {
		t.Errorf("expected delay slots 12x30m, got %dx%v", config.DelaySlotCount, config.DelaySlotDuration)
	}
}

func TestNATSConfig_KeepsConnectionCredentials(t *testing.T) {
	conn := mqnats.Config{
		URL:          testNATSURL,
		Username:     "user",
		Password:     "pass",
		Token:        "token",
		CredsFile:    "/creds/user.creds",
		NKeySeedFile: "/creds/user.nk",
		TLS:          mqnats.TLSConfig{CaFile: "/ca.crt", CertFile: "/cert.crt", KeyFile: "/key.key"},
		Stream:       mqnats.StreamConfig{Name: "ARC", SubjectPrefix: "arc"},
	}
	config := NewNATSConfig(conn)
	if config.Conn != conn {
		t.Fatalf("connection settings must be passed through unchanged: %+v", config.Conn)
	}
}

func TestNewNATSBroker_RequiresNATSConfig(t *testing.T) {
	if _, _, err := newNATSBroker(&queueConfig{Provider: QueueProviderNATS}); err == nil || !strings.Contains(err.Error(), "WithNATS") {
		t.Fatalf("missing nats config must point to WithNATS, got %v", err)
	}
}

func TestNewNATSBroker_ResolvesGroupAndPrefix(t *testing.T) {
	conn := startTestNATSServer(t)
	tests := []struct {
		name       string
		queueGroup string
		natsOpts   []NATSOption
		wantGroup  string
	}{
		{name: "explicit nats group wins", queueGroup: "queue-group", natsOpts: []NATSOption{WithNATSGroupID("nats-group"), WithNATSClientProgramName("prog")}, wantGroup: "nats-group"},
		{name: "custom queue group is used", queueGroup: "queue-group", natsOpts: []NATSOption{WithNATSClientProgramName("prog")}, wantGroup: "queue-group"},
		{name: "default queue group falls back to program", queueGroup: DefaultGroupID, natsOpts: []NATSOption{WithNATSClientProgramName("prog")}, wantGroup: "prog"},
		{name: "default program name", queueGroup: DefaultGroupID, wantGroup: "arcentra"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := &queueConfig{
				Provider:    QueueProviderNATS,
				GroupID:     tt.queueGroup,
				TopicPrefix: " lower_prefix ",
				natsConfig:  NewNATSConfig(conn, append(tt.natsOpts, WithNATSAckWait(0), WithNATSDelaySlots(0, 0))...),
			}
			broker, delay, err := newNATSBroker(config)
			if err != nil {
				t.Fatalf("new nats broker: %v", err)
			}
			t.Cleanup(func() { _ = broker.Close() })
			if config.natsConfig.GroupID != tt.wantGroup {
				t.Fatalf("expected group %q, got %q", tt.wantGroup, config.natsConfig.GroupID)
			}
			if config.natsConfig.TopicPrefix != "LOWER_PREFIX" {
				t.Fatalf("queue prefix must be inherited and normalized, got %q", config.natsConfig.TopicPrefix)
			}
			if config.natsConfig.AckWait != DefaultAckWait || config.natsConfig.DelaySlotCount != DefaultDelaySlotCount || config.natsConfig.DelaySlotDuration != DefaultDelaySlotDuration {
				t.Fatalf("invalid values must fall back to defaults: %+v", config.natsConfig)
			}
			dm, ok := delay.(*DelayTopicManager)
			if !ok {
				t.Fatalf("unexpected delay manager %T", delay)
			}
			if dm.targetTopic != "LOWER_PREFIX_TASKS" || len(dm.delayTopics) != DefaultDelaySlotCount {
				t.Fatalf("unexpected delay topics: target=%s count=%d", dm.targetTopic, len(dm.delayTopics))
			}
		})
	}
}

func TestNewTaskQueue_NATSConnectionFailure(t *testing.T) {
	conn := mqnats.Config{URL: "nats://127.0.0.1:1", ConnectTimeout: 1}
	if _, err := NewTaskQueue(WithNATS(conn)); err == nil {
		t.Fatal("unreachable nats server must fail queue creation")
	}
}

// newTestTaskQueue 创建连接内嵌 NATS 的任务队列，测试结束时自动停止
func newTestTaskQueue(t *testing.T, conn mqnats.Config, prefix string, opts ...NATSOption) TaskQueue {
	t.Helper()
	natsOpts := append([]NATSOption{WithNATSClientProgramName("nova-test"), WithNATSTopicPrefix(prefix)}, opts...)
	queue, err := NewTaskQueue(WithNATS(conn, natsOpts...))
	if err != nil {
		t.Fatalf("new task queue: %v", err)
	}
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { _ = queue.Stop() }) })
	return queue
}

func waitTask(t *testing.T, ch <-chan *Task, wait time.Duration) *Task {
	t.Helper()
	select {
	case task := <-ch:
		return task
	case <-time.After(wait):
		t.Fatal("timed out waiting for task")
		return nil
	}
}

func TestTaskQueue_DeliversTasksThroughNATS(t *testing.T) {
	conn := startTestNATSServer(t)
	queue := newTestTaskQueue(t, conn, "NOVA_E2E")
	received := make(chan *Task, 4)
	if err := queue.Start(HandlerFunc(func(_ context.Context, task *Task) error {
		received <- task
		return nil
	})); err != nil {
		t.Fatalf("start: %v", err)
	}

	priorities := []Priority{PriorityHigh, PriorityNormal, PriorityLow}
	for _, priority := range priorities {
		result, err := queue.Enqueue(&Task{Type: "job", Payload: []byte(strconv.Itoa(int(priority)))}, PriorityOpt(priority))
		if err != nil {
			t.Fatalf("enqueue %v: %v", priority, err)
		}
		if !strings.HasPrefix(result.Queue, "NOVA_E2E_PRIORITY_") {
			t.Fatalf("unexpected queue %s", result.Queue)
		}
	}
	got := map[string]bool{}
	for range priorities {
		task := waitTask(t, received, 10*time.Second)
		if task.Type != "job" {
			t.Fatalf("unexpected task type %q", task.Type)
		}
		got[string(task.Payload)] = true
	}
	for _, priority := range priorities {
		if !got[strconv.Itoa(int(priority))] {
			t.Fatalf("missing task for priority %v: %v", priority, got)
		}
	}
}

// 替代原消费组重平衡测试：处理中被停止的任务未确认，同组的新实例必须重新拿到它
func TestTaskQueue_RedeliversUncommittedTaskAfterRestart(t *testing.T) {
	conn := startTestNATSServer(t)
	first := newTestTaskQueue(t, conn, "NOVA_RESTART")
	started := make(chan *Task, 1)
	if err := first.Start(HandlerFunc(func(ctx context.Context, task *Task) error {
		select {
		case started <- task:
		default:
		}
		<-ctx.Done()
		return ctx.Err()
	})); err != nil {
		t.Fatalf("start first: %v", err)
	}
	if _, err := first.Enqueue(&Task{Type: "job", Payload: []byte("survives")}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	waitTask(t, started, 10*time.Second)
	if err := first.Stop(); err != nil {
		t.Fatalf("stop first: %v", err)
	}

	second := newTestTaskQueue(t, conn, "NOVA_RESTART")
	redelivered := make(chan *Task, 2)
	if err := second.Start(HandlerFunc(func(_ context.Context, task *Task) error {
		redelivered <- task
		return nil
	})); err != nil {
		t.Fatalf("start second: %v", err)
	}
	if task := waitTask(t, redelivered, 10*time.Second); string(task.Payload) != "survives" {
		t.Fatalf("unexpected redelivered task %q", task.Payload)
	}
	select {
	case task := <-redelivered:
		t.Fatalf("committed task delivered again: %q", task.Payload)
	case <-time.After(time.Second):
	}
}

func TestTaskQueue_KeepAliveDuringLongTask(t *testing.T) {
	conn := startTestNATSServer(t)
	var firstCount, secondCount atomic.Int32
	done := make(chan struct{})
	worker := newTestTaskQueue(t, conn, "NOVA_LONG", WithNATSAckWait(time.Second))
	if err := worker.Start(HandlerFunc(func(_ context.Context, _ *Task) error {
		firstCount.Add(1)
		// 处理时间远超确认超时
		time.Sleep(3 * time.Second)
		close(done)
		return nil
	})); err != nil {
		t.Fatalf("start worker: %v", err)
	}
	if _, err := worker.Enqueue(&Task{Type: "long"}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for firstCount.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if firstCount.Load() == 0 {
		t.Fatal("worker never received the task")
	}
	other := newTestTaskQueue(t, conn, "NOVA_LONG", WithNATSAckWait(time.Second))
	if err := other.Start(HandlerFunc(func(_ context.Context, _ *Task) error {
		secondCount.Add(1)
		return nil
	})); err != nil {
		t.Fatalf("start other: %v", err)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("long task never finished")
	}
	time.Sleep(1500 * time.Millisecond)
	if firstCount.Load() != 1 || secondCount.Load() != 0 {
		t.Fatalf("long task redelivered while in progress: worker=%d other=%d", firstCount.Load(), secondCount.Load())
	}
}

func TestTaskQueue_DeadLettersPoisonMessageAndContinues(t *testing.T) {
	conn := startTestNATSServer(t)
	deadLetters := newTestNATSConsumer(t, conn, "dead-letter-reader", []string{"NOVA_POISON_DEAD_LETTER"})
	producer, err := mqnats.NewProducer(conn, "poison-producer")
	if err != nil {
		t.Fatalf("new producer: %v", err)
	}
	t.Cleanup(producer.Close)
	if err := producer.Publish(context.Background(), "NOVA_POISON_PRIORITY_NORMAL", "poison", []byte("{not a task"), nil); err != nil {
		t.Fatalf("publish poison: %v", err)
	}

	queue := newTestTaskQueue(t, conn, "NOVA_POISON")
	received := make(chan *Task, 2)
	if err := queue.Start(HandlerFunc(func(_ context.Context, task *Task) error {
		received <- task
		return nil
	})); err != nil {
		t.Fatalf("start: %v", err)
	}
	dead := readTestNATSMessage(t, deadLetters, 10*time.Second)
	if string(dead.Value) != "{not a task" || dead.Key != "poison" {
		t.Fatalf("dead letter must keep the original message, got key=%q value=%q", dead.Key, dead.Value)
	}
	if !strings.Contains(dead.Headers["error"], "decode") {
		t.Fatalf("dead letter must carry the decode error, got %v", dead.Headers)
	}

	if _, err := queue.Enqueue(&Task{Type: "after-poison"}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if task := waitTask(t, received, 10*time.Second); task.Type != "after-poison" {
		t.Fatalf("unexpected task %q", task.Type)
	}
}
