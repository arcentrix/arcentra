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
	"errors"
	"testing"
	"time"

	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
)

const testTaskID = "task-123"

func TestDelayTopicFormat(t *testing.T) {
	if delayTopicFormat != "%s_DELAY_%d" {
		t.Errorf("expected delayTopicFormat to be '%%s_DELAY_%%d', got %s", delayTopicFormat)
	}
}

func TestDelayMessage_Fields(t *testing.T) {
	now := time.Now()
	task := &Task{Type: "test", Payload: []byte("data")}
	executeAt := now.Add(1 * time.Hour)

	msg := DelayMessage{
		TaskID:      testTaskID,
		Task:        task,
		TargetTopic: "target-topic",
		TargetQueue: "target-queue",
		Priority:    PriorityHigh,
		ExecuteAt:   executeAt,
		CreatedAt:   now,
	}

	if msg.TaskID != testTaskID {
		t.Errorf("expected TaskID to be '%s', got %s", testTaskID, msg.TaskID)
	}
	if msg.Task != task {
		t.Error("expected Task to match")
	}
	if msg.TargetTopic != "target-topic" {
		t.Errorf("expected TargetTopic to be 'target-topic', got %s", msg.TargetTopic)
	}
	if msg.TargetQueue != "target-queue" {
		t.Errorf("expected TargetQueue to be 'target-queue', got %s", msg.TargetQueue)
	}
	if msg.Priority != PriorityHigh {
		t.Errorf("expected Priority to be PriorityHigh, got %v", msg.Priority)
	}
	if !msg.ExecuteAt.Equal(executeAt) {
		t.Errorf("expected ExecuteAt to be %v, got %v", executeAt, msg.ExecuteAt)
	}
	if !msg.CreatedAt.Equal(now) {
		t.Errorf("expected CreatedAt to be %v, got %v", now, msg.CreatedAt)
	}
}

func TestDelayMessage_EmptyFields(t *testing.T) {
	msg := DelayMessage{}

	if msg.TaskID != "" {
		t.Error("expected TaskID to be empty")
	}
	if msg.Task != nil {
		t.Error("expected Task to be nil")
	}
	if msg.TargetTopic != "" {
		t.Error("expected TargetTopic to be empty")
	}
	if msg.TargetQueue != "" {
		t.Error("expected TargetQueue to be empty")
	}
	if msg.Priority != 0 {
		t.Error("expected Priority to be 0")
	}
	if !msg.ExecuteAt.IsZero() {
		t.Error("expected ExecuteAt to be zero")
	}
	if !msg.CreatedAt.IsZero() {
		t.Error("expected CreatedAt to be zero")
	}
}

func TestDelayTopicManager_TopicsAndSlotSelection(t *testing.T) {
	dm := NewDelayTopicManager(nil, nil, "Q_TASKS", 4, time.Hour)
	want := []string{"Q_TASKS_DELAY_0", "Q_TASKS_DELAY_1", "Q_TASKS_DELAY_2", "Q_TASKS_DELAY_3"}
	if len(dm.delayTopics) != len(want) {
		t.Fatalf("unexpected delay topics %v", dm.delayTopics)
	}
	for i := range want {
		if dm.delayTopics[i] != want[i] {
			t.Fatalf("unexpected delay topics %v", dm.delayTopics)
		}
	}
	now := time.Now()
	cases := map[time.Duration]int{-time.Hour: 0, 30 * time.Minute: 0, 90 * time.Minute: 1, 150 * time.Minute: 2, 100 * time.Hour: 3}
	for delay, slot := range cases {
		if got := dm.selectDelayTopic(now.Add(delay)); got != slot {
			t.Errorf("delay %v: expected slot %d, got %d", delay, slot, got)
		}
	}
}

// newTestDelayManager 创建连接内嵌 NATS 的延迟管理器
func newTestDelayManager(t *testing.T, conn mqnats.Config, group string, slotCount int) (*DelayTopicManager, *mqnats.Consumer) {
	t.Helper()
	producer, err := mqnats.NewProducer(conn, "delay-producer")
	if err != nil {
		t.Fatalf("new producer: %v", err)
	}
	t.Cleanup(producer.Close)
	consumer, err := mqnats.NewConsumer(conn, "delay-consumer", mqnats.WithConsumerGroupID(group), mqnats.WithConsumerEnableAutoCommit(false))
	if err != nil {
		t.Fatalf("new delay consumer: %v", err)
	}
	t.Cleanup(func() { _ = consumer.Close() })
	return NewDelayTopicManager(producer, consumer, "DELAYQ_TASKS", slotCount, time.Hour), consumer
}

func TestDelayTopicManager_DueTaskGoesStraightToTargetQueue(t *testing.T) {
	conn := startTestNATSServer(t)
	target := newTestNATSConsumer(t, conn, "target-reader", []string{"DELAYQ_PRIORITY_HIGH"})
	dm, _ := newTestDelayManager(t, conn, "delay-due", 4)

	if err := dm.EnqueueDelay(&Task{Type: "due", Payload: []byte("now")}, time.Now().Add(-time.Second), "DELAYQ_PRIORITY_HIGH", PriorityHigh); err != nil {
		t.Fatalf("enqueue delay: %v", err)
	}
	msg := readTestNATSMessage(t, target, 5*time.Second)
	var taskMsg TaskMessage
	if err := DefaultMessageCodec.Decode(msg.Value, &taskMsg); err != nil {
		t.Fatalf("decode task message: %v", err)
	}
	if taskMsg.Task == nil || taskMsg.Task.Type != "due" || taskMsg.Queue != "DELAYQ_PRIORITY_HIGH" || taskMsg.Priority != PriorityHigh {
		t.Fatalf("unexpected task message %+v", taskMsg)
	}
	if msg.Key != taskMsg.TaskID || msg.Headers["task_type"] != "due" || msg.Headers["queue"] != "DELAYQ_PRIORITY_HIGH" {
		t.Fatalf("unexpected key or headers: key=%q headers=%v", msg.Key, msg.Headers)
	}
}

func TestDelayTopicManager_LongDelayIsParkedOnSlotTopic(t *testing.T) {
	conn := startTestNATSServer(t)
	dm, _ := newTestDelayManager(t, conn, "delay-park", 48)
	executeAt := time.Now().Add(30 * time.Hour)
	if executeAt.Sub(time.Now()) < dm.maxTimerWheelDelay() {
		t.Fatalf("test delay must exceed the timer wheel range %v", dm.maxTimerWheelDelay())
	}
	slot := dm.selectDelayTopic(executeAt)
	parked := newTestNATSConsumer(t, conn, "slot-reader", []string{dm.delayTopics[slot]})

	if err := dm.EnqueueDelay(&Task{Type: "later"}, executeAt, "DELAYQ_PRIORITY_LOW", PriorityLow); err != nil {
		t.Fatalf("enqueue delay: %v", err)
	}
	msg := readTestNATSMessage(t, parked, 5*time.Second)
	var delayMsg DelayMessage
	if err := DefaultMessageCodec.Decode(msg.Value, &delayMsg); err != nil {
		t.Fatalf("decode delay message: %v", err)
	}
	if delayMsg.Task == nil || delayMsg.Task.Type != "later" || delayMsg.TargetQueue != "DELAYQ_PRIORITY_LOW" || delayMsg.TargetTopic != "DELAYQ_TASKS" {
		t.Fatalf("unexpected delay message %+v", delayMsg)
	}
	if !delayMsg.ExecuteAt.Equal(executeAt) {
		t.Fatalf("execute time changed: %v != %v", delayMsg.ExecuteAt, executeAt)
	}
	if msg.Headers["target_queue"] != "DELAYQ_PRIORITY_LOW" || msg.Headers["execute_at"] != executeAt.Format(time.RFC3339) {
		t.Fatalf("unexpected headers %v", msg.Headers)
	}
}

func TestDelayTopicManager_ForwardsExpiredDelayMessageAndAcks(t *testing.T) {
	conn := startTestNATSServer(t)
	target := newTestNATSConsumer(t, conn, "target-reader", []string{"DELAYQ_PRIORITY_NORMAL"})
	dm, _ := newTestDelayManager(t, conn, "delay-forward", 4)

	// 模拟进程重启后在延迟主题中留下的已到期消息
	payload, err := DefaultMessageCodec.Encode(&DelayMessage{
		TaskID:      testTaskID,
		Task:        &Task{Type: "expired"},
		TargetTopic: "DELAYQ_TASKS",
		TargetQueue: "DELAYQ_PRIORITY_NORMAL",
		Priority:    PriorityNormal,
		ExecuteAt:   time.Now().Add(-time.Minute),
		CreatedAt:   time.Now().Add(-2 * time.Hour),
	})
	if err != nil {
		t.Fatalf("encode delay message: %v", err)
	}
	// 先发布无法解码的消息，转发结果到达时它一定已被处理
	if err := dm.producer.Publish(context.Background(), dm.delayTopics[1], "", []byte("garbage"), nil); err != nil {
		t.Fatalf("publish garbage: %v", err)
	}
	if err := dm.producer.Publish(context.Background(), dm.delayTopics[0], "", payload, nil); err != nil {
		t.Fatalf("publish delay message: %v", err)
	}

	if err := dm.Start(); err != nil {
		t.Fatalf("start delay manager: %v", err)
	}
	msg := readTestNATSMessage(t, target, 5*time.Second)
	var taskMsg TaskMessage
	if err := DefaultMessageCodec.Decode(msg.Value, &taskMsg); err != nil {
		t.Fatalf("decode task message: %v", err)
	}
	if taskMsg.Task == nil || taskMsg.Task.Type != "expired" {
		t.Fatalf("unexpected forwarded task %+v", taskMsg)
	}
	if err := dm.Stop(); err != nil {
		t.Fatalf("stop delay manager: %v", err)
	}

	// 转发成功和无法解码的延迟消息都已确认，同组的新消费者不应再收到
	again := newTestNATSConsumer(t, conn, "delay-consumer-2", dm.delayTopics, mqnats.WithConsumerGroupID("delay-forward"), mqnats.WithConsumerEnableAutoCommit(false))
	if extra, err := again.ReadMessage(time.Second); err == nil {
		t.Fatalf("delay message redelivered after forwarding: %q", extra.Value)
	} else if !errors.Is(err, mqnats.ErrTimeout) {
		t.Fatalf("read: %v", err)
	}
}
