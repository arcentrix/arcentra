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

package nova

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
	"golang.org/x/sync/errgroup"
)

const (
	// delayTopicFormat 延迟主题名称格式
	delayTopicFormat = "%s_DELAY_%d"
)

// DelayTopicManager 用按时间分片的多个延迟主题管理延迟任务
type DelayTopicManager struct {
	producer     *mqnats.Producer
	consumer     *mqnats.Consumer
	delayTopics  []string      // 延迟主题列表
	targetTopic  string        // 到期后发送的目标主题
	slotDuration time.Duration // 每个延迟主题的时间跨度
	slotCount    int           // 延迟主题数量
	timerWheel   *TimerWheel   // 精确控制短延迟的时间轮
	codec        MessageCodec  // 消息编解码器
	ctx          context.Context
	cancel       context.CancelFunc
	eg           *errgroup.Group
}

// DelayMessage 表示延迟消息结构
type DelayMessage struct {
	TaskID      string    `json:"task_id"`
	Task        *Task     `json:"task"`
	TargetTopic string    `json:"target_topic"`
	TargetQueue string    `json:"target_queue"`
	Priority    Priority  `json:"priority"`
	ExecuteAt   time.Time `json:"execute_at"`
	CreatedAt   time.Time `json:"created_at"`
}

// NewDelayTopicManager 创建延迟主题管理器
func NewDelayTopicManager(
	producer *mqnats.Producer,
	consumer *mqnats.Consumer,
	targetTopic string,
	slotCount int,
	slotDuration time.Duration,
) *DelayTopicManager {
	ctx, cancel := context.WithCancel(context.Background())
	dm := &DelayTopicManager{
		eg:           &errgroup.Group{},
		producer:     producer,
		consumer:     consumer,
		targetTopic:  targetTopic,
		slotCount:    slotCount,
		slotDuration: slotDuration,
		codec:        DefaultMessageCodec,
		ctx:          ctx,
		cancel:       cancel,
		timerWheel:   NewTimerWheel(DefaultDelaySlotCount, DefaultDelaySlotDuration.Milliseconds()),
	}
	dm.delayTopics = make([]string, slotCount)
	for i := 0; i < slotCount; i++ {
		dm.delayTopics[i] = fmt.Sprintf(delayTopicFormat, targetTopic, i)
	}
	return dm
}

// Start 启动延迟主题管理器
func (dm *DelayTopicManager) Start() error {
	dm.timerWheel.Start()
	topics := make([]string, len(dm.delayTopics))
	copy(topics, dm.delayTopics)
	if err := dm.consumer.Subscribe(topics); err != nil {
		return fmt.Errorf("failed to subscribe delay topics: %w", err)
	}
	dm.eg.Go(func() error {
		return dm.consumeDelayMessages(dm.ctx)
	})
	return nil
}

// Stop 停止延迟主题管理器
func (dm *DelayTopicManager) Stop() error {
	dm.cancel()
	dm.timerWheel.Stop()
	if err := dm.eg.Wait(); err != nil {
		return fmt.Errorf("failed to stop delay topic manager: %w", err)
	}
	return nil
}

func (dm *DelayTopicManager) maxTimerWheelDelay() time.Duration {
	return time.Duration(dm.timerWheel.GetSlotCount()) * time.Duration(dm.timerWheel.GetTickMs()) * time.Millisecond
}

// EnqueueDelay 加入一个延迟任务
func (dm *DelayTopicManager) EnqueueDelay(
	task *Task,
	executeAt time.Time,
	targetQueue string,
	priority Priority,
) error {
	now := time.Now()
	if !executeAt.After(now) {
		return dm.sendToTargetTopic(task, targetQueue, priority)
	}
	if executeAt.Sub(now) < dm.maxTimerWheelDelay() {
		dm.timerWheel.AddAt(task, executeAt, func(t *Task) {
			_ = dm.sendToTargetTopic(t, targetQueue, priority)
		})
		return nil
	}

	delayMsg := &DelayMessage{
		TaskID:      generateTaskID(),
		Task:        task,
		TargetTopic: dm.targetTopic,
		TargetQueue: targetQueue,
		Priority:    priority,
		ExecuteAt:   executeAt,
		CreatedAt:   now,
	}
	delayTopic := dm.delayTopics[dm.selectDelayTopic(executeAt)]
	msgData, err := dm.codec.Encode(delayMsg)
	if err != nil {
		return fmt.Errorf("failed to encode delay message: %w", err)
	}
	key := fmt.Sprintf("%d", executeAt.Unix())
	headers := map[string]string{
		"execute_at":   executeAt.Format(time.RFC3339),
		"target_topic": dm.targetTopic,
		"target_queue": targetQueue,
		"priority":     strconv.Itoa(int(priority)),
	}
	if err := dm.producer.Publish(dm.ctx, delayTopic, key, msgData, headers); err != nil {
		return fmt.Errorf("failed to produce delay message: %w", err)
	}
	return nil
}

// selectDelayTopic 根据执行时间选择延迟主题
func (dm *DelayTopicManager) selectDelayTopic(executeAt time.Time) int {
	slotIndex := int(time.Until(executeAt) / dm.slotDuration)
	if slotIndex >= dm.slotCount {
		slotIndex = dm.slotCount - 1
	}
	if slotIndex < 0 {
		slotIndex = 0
	}
	return slotIndex
}

// consumeDelayMessages 消费延迟主题；消息转交给目标主题或时间轮后才确认
func (dm *DelayTopicManager) consumeDelayMessages(ctx context.Context) error {
	for ctx.Err() == nil {
		msg, err := dm.consumer.ReadMessage(500 * time.Millisecond)
		if err != nil {
			if !errors.Is(err, mqnats.ErrTimeout) {
				sleepContext(ctx, 250*time.Millisecond)
			}
			continue
		}
		var delayMsg DelayMessage
		if err := dm.codec.Decode(msg.Value, &delayMsg); err != nil {
			// 无法解码的消息无法重试，确认后丢弃
			_ = dm.consumer.CommitMessage(msg)
			continue
		}
		remaining := time.Until(delayMsg.ExecuteAt)
		switch {
		case remaining <= 0:
			if err := dm.sendToTargetTopic(delayMsg.Task, delayMsg.TargetQueue, delayMsg.Priority); err == nil {
				_ = dm.consumer.CommitMessage(msg)
			}
		case remaining < dm.maxTimerWheelDelay():
			// 到期发送成功后再确认；进程退出时未确认的消息会重新投递
			current := msg
			dm.timerWheel.AddAt(delayMsg.Task, delayMsg.ExecuteAt, func(t *Task) {
				if err := dm.sendToTargetTopic(t, delayMsg.TargetQueue, delayMsg.Priority); err == nil {
					_ = dm.consumer.CommitMessage(current)
				}
			})
		default:
			if err := dm.EnqueueDelay(delayMsg.Task, delayMsg.ExecuteAt, delayMsg.TargetQueue, delayMsg.Priority); err == nil {
				_ = dm.consumer.CommitMessage(msg)
			}
		}
	}
	return nil
}

// sendToTargetTopic 把任务发送到目标主题
func (dm *DelayTopicManager) sendToTargetTopic(task *Task, queue string, priority Priority) error {
	taskMsg := &TaskMessage{
		TaskID:   generateTaskID(),
		Task:     task,
		Queue:    queue,
		Priority: priority,
	}
	msgData, err := dm.codec.Encode(taskMsg)
	if err != nil {
		return fmt.Errorf("failed to encode task message: %w", err)
	}
	headers := map[string]string{
		"queue":     queue,
		"priority":  strconv.Itoa(int(priority)),
		"task_type": task.Type,
	}
	if err = dm.producer.Publish(dm.ctx, queue, taskMsg.TaskID, msgData, headers); err != nil {
		return fmt.Errorf("failed to produce task message: %w", err)
	}
	return nil
}

// SetCodec 设置消息编解码器
func (dm *DelayTopicManager) SetCodec(codec MessageCodec) {
	dm.codec = codec
}
