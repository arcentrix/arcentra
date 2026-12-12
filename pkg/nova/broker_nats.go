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
	"strings"
	"sync"
	"time"

	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
)

// NATSConfig 表示基于 NATS JetStream 的任务队列配置
type NATSConfig struct {
	Conn              mqnats.Config // NATS 连接与流配置
	GroupID           string        // 消费组名称（对应 durable 消费者）
	TopicPrefix       string        // 主题前缀
	ClientProgram     string        // 客户端程序名
	DelaySlotCount    int           // 延迟主题分片数量
	DelaySlotDuration time.Duration // 每个延迟分片的时长
	AutoCommit        bool          // 是否读到消息即确认
	AckWait           time.Duration // 确认超时
}

// NewNATSConfig 用选项模式创建 NATS 任务队列配置
func NewNATSConfig(conn mqnats.Config, opts ...NATSOption) *NATSConfig {
	config := &NATSConfig{
		Conn:              conn,
		DelaySlotCount:    DefaultDelaySlotCount,
		DelaySlotDuration: DefaultDelaySlotDuration,
		AutoCommit:        DefaultAutoCommit,
		AckWait:           DefaultAckWait,
	}
	for _, opt := range opts {
		opt(config)
	}
	return config
}

// natsBroker 是基于 NATS JetStream 的 broker 实现
type natsBroker struct {
	producer      *mqnats.Producer
	consumer      *mqnats.Consumer
	delayConsumer *mqnats.Consumer
	config        *NATSConfig
	mu            sync.RWMutex
}

// newNATSBroker 创建 NATS broker 和延迟管理器
func newNATSBroker(config *queueConfig) (MessageQueueBroker, DelayManager, error) {
	natsConfig := config.natsConfig
	if natsConfig == nil {
		return nil, nil, fmt.Errorf("nats configuration is required, use WithNATS")
	}
	if strings.TrimSpace(natsConfig.TopicPrefix) == "" {
		natsConfig.TopicPrefix = config.TopicPrefix
	}
	natsConfig.TopicPrefix = normalizeQueuePrefix(natsConfig.TopicPrefix)
	if natsConfig.DelaySlotCount <= 0 {
		natsConfig.DelaySlotCount = DefaultDelaySlotCount
	}
	if natsConfig.DelaySlotDuration <= 0 {
		natsConfig.DelaySlotDuration = DefaultDelaySlotDuration
	}
	if natsConfig.AckWait <= 0 {
		natsConfig.AckWait = DefaultAckWait
	}

	programName := strings.TrimSpace(natsConfig.ClientProgram)
	if programName == "" {
		programName = "arcentra"
	}
	consumerGroupID := strings.TrimSpace(natsConfig.GroupID)
	if consumerGroupID == "" {
		queueGroupID := strings.TrimSpace(config.GroupID)
		if queueGroupID != "" && queueGroupID != DefaultGroupID {
			consumerGroupID = queueGroupID
		}
	}
	if consumerGroupID == "" {
		consumerGroupID = programName
	}
	natsConfig.GroupID = consumerGroupID

	producer, err := mqnats.NewProducer(natsConfig.Conn, programName)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create producer: %w", err)
	}
	consumer, err := mqnats.NewConsumer(natsConfig.Conn, programName,
		mqnats.WithConsumerGroupID(consumerGroupID),
		mqnats.WithConsumerEnableAutoCommit(natsConfig.AutoCommit),
		mqnats.WithConsumerAckWait(natsConfig.AckWait),
	)
	if err != nil {
		producer.Close()
		return nil, nil, fmt.Errorf("failed to create consumer: %w", err)
	}

	// 延迟消息与普通作业必须由独立消费者读取，避免互相抢走消息
	targetTopic := fmt.Sprintf("%s_TASKS", natsConfig.TopicPrefix)
	delayConsumer, err := mqnats.NewConsumer(natsConfig.Conn, programName+"-delay",
		mqnats.WithConsumerGroupID(consumerGroupID+"-delay"),
		mqnats.WithConsumerEnableAutoCommit(false),
		mqnats.WithConsumerAckWait(natsConfig.AckWait),
	)
	if err != nil {
		_ = consumer.Close()
		producer.Close()
		return nil, nil, fmt.Errorf("create delay consumer: %w", err)
	}
	broker := &natsBroker{producer: producer, consumer: consumer, delayConsumer: delayConsumer, config: natsConfig}
	delayManager := NewDelayTopicManager(producer, delayConsumer, targetTopic, natsConfig.DelaySlotCount, natsConfig.DelaySlotDuration)
	return broker, delayManager, nil
}

// ProducerMessage 发送单条消息
func (b *natsBroker) ProducerMessage(ctx context.Context, topic string, key string, value []byte, headers map[string]string) error {
	b.mu.RLock()
	producer := b.producer
	b.mu.RUnlock()
	if producer == nil {
		return fmt.Errorf("broker is closed")
	}
	if err := producer.Publish(ctx, topic, key, value, headers); err != nil {
		return fmt.Errorf("failed to send message: %w", err)
	}
	return nil
}

// ProducerBatchMessages 批量发送消息
func (b *natsBroker) ProducerBatchMessages(ctx context.Context, topic string, messages []Message) error {
	var firstErr error
	for _, msg := range messages {
		if err := b.ProducerMessage(ctx, topic, msg.Key, msg.Value, msg.Headers); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return fmt.Errorf("failed to send batch: %w", firstErr)
	}
	return nil
}

// Subscribe 订阅主题并逐条处理；当前消息成功处理并确认前不读取下一条
func (b *natsBroker) Subscribe(ctx context.Context, topics []string, handler MessageHandler) error {
	b.mu.RLock()
	consumer := b.consumer
	b.mu.RUnlock()
	if consumer == nil {
		return fmt.Errorf("broker is closed")
	}
	if err := consumer.Subscribe(topics); err != nil {
		return fmt.Errorf("failed to subscribe topics: %w", err)
	}

	for {
		if ctx.Err() != nil {
			return nil
		}
		msg, err := consumer.ReadMessage(500 * time.Millisecond)
		if err != nil {
			if !errors.Is(err, mqnats.ErrTimeout) && ctx.Err() == nil {
				// 连接抖动时稍等再拉取，避免空转
				sleepContext(ctx, 250*time.Millisecond)
			}
			continue
		}

		message := &Message{Key: msg.Key, Value: msg.Value, Headers: msg.Headers}
		if err := retryDelivery(ctx, func() error { return handler(ctx, message) }); err != nil {
			var poison permanentDeliveryError
			if !errors.As(err, &poison) {
				return err
			}
			// 成功保留原始毒消息后再确认，避免丢失或阻塞后续任务
			if err := retryDelivery(ctx, func() error {
				return b.ProducerMessage(ctx, b.config.TopicPrefix+"_DEAD_LETTER", message.Key, message.Value, map[string]string{"error": poison.Error()})
			}); err != nil {
				return err
			}
		}
		if !b.config.AutoCommit {
			// 确认失败时消息会在确认超时后重投，重放由作业 claim 防重
			_ = retryDelivery(ctx, func() error { return consumer.CommitMessage(msg) })
		}
	}
}

func sleepContext(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

// Close 关闭生产者和消费者
func (b *natsBroker) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	var errs []error
	if b.consumer != nil {
		if err := b.consumer.Close(); err != nil {
			errs = append(errs, fmt.Errorf("failed to close consumer: %w", err))
		}
		b.consumer = nil
	}
	if b.delayConsumer != nil {
		if err := b.delayConsumer.Close(); err != nil {
			errs = append(errs, fmt.Errorf("failed to close delay consumer: %w", err))
		}
		b.delayConsumer = nil
	}
	if b.producer != nil {
		b.producer.Close()
		b.producer = nil
	}
	return errors.Join(errs...)
}
