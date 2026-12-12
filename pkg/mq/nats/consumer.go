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
	"strings"
	"sync"
	"time"

	"github.com/arcentrix/arcentra/pkg/safe"
	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

const (
	// DefaultAckWait 默认确认超时；处理中的消息会定期续期，不会因处理时间长而被重投
	DefaultAckWait = 30 * time.Second
	// DefaultInactiveThreshold 无消费组（临时）消费者在断开后被服务器清理的时间
	DefaultInactiveThreshold = 5 * time.Minute
	// OffsetEarliest 新消费组从流中最早的消息开始消费
	OffsetEarliest = "earliest"
	// OffsetLatest 新消费组只消费创建之后的新消息
	OffsetLatest = "latest"
)

// ConsumerConfig 表示消费者配置
type ConsumerConfig struct {
	// GroupID 为消费组名称，同名消费者共享一个 durable 消费者并竞争消费；为空时每个实例都收到全部消息
	GroupID string
	// AutoOffsetReset 为新消费组的起始位置：earliest 或 latest，默认 earliest
	AutoOffsetReset string
	// EnableAutoCommit 为 true 时读到消息即确认，默认 true
	EnableAutoCommit *bool
	// AckWait 为确认超时，默认 30 秒
	AckWait time.Duration
	// InactiveThreshold 为消费者无活动后的清理时间；有消费组时默认不清理
	InactiveThreshold time.Duration
}

// ConsumerOption 定义消费者可选配置
type ConsumerOption func(*ConsumerConfig)

// WithConsumerGroupID 设置消费组名称
func WithConsumerGroupID(groupID string) ConsumerOption {
	return func(conf *ConsumerConfig) {
		conf.GroupID = groupID
	}
}

// WithConsumerAutoOffsetReset 设置新消费组的起始位置
func WithConsumerAutoOffsetReset(reset string) ConsumerOption {
	return func(conf *ConsumerConfig) {
		conf.AutoOffsetReset = reset
	}
}

// WithConsumerEnableAutoCommit 设置是否读到消息即确认
func WithConsumerEnableAutoCommit(enable bool) ConsumerOption {
	return func(conf *ConsumerConfig) {
		conf.EnableAutoCommit = &enable
	}
}

// WithConsumerAckWait 设置确认超时
func WithConsumerAckWait(ackWait time.Duration) ConsumerOption {
	return func(conf *ConsumerConfig) {
		conf.AckWait = ackWait
	}
}

// WithConsumerInactiveThreshold 设置消费者无活动后的清理时间
func WithConsumerInactiveThreshold(threshold time.Duration) ConsumerOption {
	return func(conf *ConsumerConfig) {
		conf.InactiveThreshold = threshold
	}
}

// Message 表示读到的一条消息
type Message struct {
	// Topic 为发布时使用的主题
	Topic string
	// Key 为发布时设置的业务键
	Key string
	// Value 为消息内容
	Value []byte
	// Headers 为业务头部（不含内部头部）
	Headers map[string]string
	// Sequence 为消息在流中的序号，可用于去重
	Sequence uint64

	raw  jetstream.Msg
	stop chan struct{}
	once sync.Once
}

func (m *Message) stopKeepAlive() {
	if m == nil || m.stop == nil {
		return
	}
	m.once.Do(func() { close(m.stop) })
}

// Consumer 从 JetStream 拉取消息；手动确认模式下处理中的消息会定期续期
type Consumer struct {
	conf     Config
	cc       ConsumerConfig
	clientID string
	nc       *natsgo.Conn
	js       jetstream.JetStream
	topics   []string

	mu       sync.Mutex
	cons     jetstream.Consumer
	inflight map[*Message]struct{}
	closed   bool
}

// NewConsumer 创建 JetStream 消费者，调用 Subscribe 后开始消费
func NewConsumer(conf Config, clientID string, opts ...ConsumerOption) (*Consumer, error) {
	conf.Normalize()
	cc := ConsumerConfig{AutoOffsetReset: OffsetEarliest}
	for _, opt := range opts {
		opt(&cc)
	}
	switch strings.ToLower(strings.TrimSpace(cc.AutoOffsetReset)) {
	case "", OffsetEarliest:
		cc.AutoOffsetReset = OffsetEarliest
	case OffsetLatest:
		cc.AutoOffsetReset = OffsetLatest
	default:
		return nil, fmt.Errorf("unsupported autoOffsetReset %q, use earliest or latest", cc.AutoOffsetReset)
	}
	if cc.AckWait <= 0 {
		cc.AckWait = DefaultAckWait
	}
	if cc.GroupID == "" && cc.InactiveThreshold <= 0 {
		cc.InactiveThreshold = DefaultInactiveThreshold
	}
	ctx, cancel := context.WithTimeout(context.Background(), connectBudget(conf))
	defer cancel()
	nc, js, err := connect(ctx, conf, clientID)
	if err != nil {
		return nil, fmt.Errorf("create nats consumer: %w", err)
	}
	return &Consumer{conf: conf, cc: cc, clientID: clientID, nc: nc, js: js, inflight: map[*Message]struct{}{}}, nil
}

func (c *Consumer) autoCommit() bool {
	return c.cc.EnableAutoCommit == nil || *c.cc.EnableAutoCommit
}

// Subscribe 订阅主题；有消费组时创建或更新同名 durable 消费者
func (c *Consumer) Subscribe(topics []string) error {
	if c == nil || c.js == nil {
		return fmt.Errorf("consumer is not initialized")
	}
	if len(topics) == 0 {
		return fmt.Errorf("topics is required")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return fmt.Errorf("consumer is closed")
	}
	c.topics = append([]string(nil), topics...)
	return c.bindLocked()
}

func (c *Consumer) bindLocked() error {
	subjects := make([]string, 0, len(c.topics))
	seen := map[string]struct{}{}
	for _, topic := range c.topics {
		subject := c.conf.Subject(topic)
		if _, ok := seen[subject]; ok {
			continue
		}
		seen[subject] = struct{}{}
		subjects = append(subjects, subject)
	}
	consConf := jetstream.ConsumerConfig{
		AckPolicy:         jetstream.AckExplicitPolicy,
		AckWait:           c.cc.AckWait,
		MaxDeliver:        -1,
		InactiveThreshold: c.cc.InactiveThreshold,
	}
	if len(subjects) == 1 {
		consConf.FilterSubject = subjects[0]
	} else {
		consConf.FilterSubjects = subjects
	}
	if c.cc.AutoOffsetReset == OffsetLatest {
		consConf.DeliverPolicy = jetstream.DeliverNewPolicy
	} else {
		consConf.DeliverPolicy = jetstream.DeliverAllPolicy
	}
	if c.cc.GroupID != "" {
		consConf.Durable = sanitizeName(c.cc.GroupID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var (
		cons jetstream.Consumer
		err  error
	)
	if consConf.Durable != "" {
		cons, err = c.js.CreateOrUpdateConsumer(ctx, c.conf.Stream.Name, consConf)
	} else {
		cons, err = c.js.CreateConsumer(ctx, c.conf.Stream.Name, consConf)
	}
	if err != nil {
		return fmt.Errorf("create nats consumer on %v: %w", subjects, err)
	}
	c.cons = cons
	return nil
}

// ReadMessage 在超时时间内读取一条消息；没有消息时返回 ErrTimeout
func (c *Consumer) ReadMessage(timeout time.Duration) (*Message, error) {
	if c == nil || c.js == nil {
		return nil, fmt.Errorf("consumer is not initialized")
	}
	if timeout <= 0 {
		timeout = 100 * time.Millisecond
	}
	c.mu.Lock()
	cons, closed := c.cons, c.closed
	c.mu.Unlock()
	if closed {
		return nil, fmt.Errorf("consumer is closed")
	}
	if cons == nil {
		return nil, fmt.Errorf("consumer is not subscribed")
	}
	started := time.Now()
	raw, err := cons.Next(jetstream.FetchMaxWait(timeout))
	if err != nil {
		if errors.Is(err, natsgo.ErrTimeout) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, jetstream.ErrNoMessages) {
			return nil, ErrTimeout
		}
		if errors.Is(err, jetstream.ErrConsumerNotFound) || errors.Is(err, jetstream.ErrConsumerDeleted) || errors.Is(err, jetstream.ErrStreamNotFound) || errors.Is(err, natsgo.ErrNoResponders) {
			// 临时消费者被服务器清理，或流被删除、内存流随服务器重启丢失时，重新创建流和消费者
			c.mu.Lock()
			if !c.closed {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				if ensureErr := ensureStream(ctx, c.js, c.conf.Stream); ensureErr != nil {
					err = errors.Join(err, ensureErr)
				} else if bindErr := c.bindLocked(); bindErr != nil {
					err = errors.Join(err, bindErr)
				}
				cancel()
			}
			c.mu.Unlock()
		}
		// 断线等错误会立即返回；补足等待时间，避免调用方循环空转
		if wait := timeout - time.Since(started); wait > 0 {
			time.Sleep(wait)
		}
		return nil, fmt.Errorf("read nats message: %w", err)
	}
	msg := toMessage(raw)
	if c.autoCommit() {
		if err := ackMessage(raw); err != nil {
			return nil, err
		}
		return msg, nil
	}
	c.keepAlive(msg)
	return msg, nil
}

func toMessage(raw jetstream.Msg) *Message {
	msg := &Message{Value: raw.Data(), Headers: map[string]string{}, raw: raw}
	for k, values := range raw.Headers() {
		if len(values) == 0 {
			continue
		}
		switch k {
		case HeaderKey:
			msg.Key = values[0]
		case HeaderTopic:
			msg.Topic = values[0]
		default:
			if strings.HasPrefix(k, "Nats-") {
				continue
			}
			msg.Headers[k] = values[0]
		}
	}
	if meta, err := raw.Metadata(); err == nil && meta != nil {
		msg.Sequence = meta.Sequence.Stream
	}
	return msg
}

// keepAlive 在消息被确认前定期告知服务器仍在处理，避免长作业被重复投递
func (c *Consumer) keepAlive(msg *Message) {
	msg.stop = make(chan struct{})
	c.mu.Lock()
	c.inflight[msg] = struct{}{}
	c.mu.Unlock()
	interval := c.cc.AckWait / 3
	if interval < 100*time.Millisecond {
		interval = 100 * time.Millisecond
	}
	safe.Go(func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-msg.stop:
				return
			case <-ticker.C:
				_ = msg.raw.InProgress()
			}
		}
	})
}

func ackMessage(raw jetstream.Msg) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := raw.DoubleAck(ctx); err != nil {
		return fmt.Errorf("ack nats message: %w", err)
	}
	return nil
}

// CommitMessage 确认消息已处理；自动确认模式下为空操作
func (c *Consumer) CommitMessage(msg *Message) error {
	if c == nil || c.js == nil {
		return fmt.Errorf("consumer is not initialized")
	}
	if msg == nil || msg.raw == nil {
		return fmt.Errorf("message is required")
	}
	if c.autoCommit() {
		return nil
	}
	c.mu.Lock()
	delete(c.inflight, msg)
	c.mu.Unlock()
	msg.stopKeepAlive()
	return ackMessage(msg.raw)
}

// Close 停止续期、交还未确认的消息并关闭连接
func (c *Consumer) Close() error {
	if c == nil || c.nc == nil {
		return nil
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	for msg := range c.inflight {
		msg.stopKeepAlive()
		// 尽快交还未确认的消息，让同组的其他实例立即重新处理
		_ = msg.raw.Nak()
	}
	c.inflight = map[*Message]struct{}{}
	c.mu.Unlock()
	c.nc.Close()
	return nil
}
