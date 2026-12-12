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
	"sync"
	"time"

	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// Producer 向 JetStream 发布消息，每次发布都等待服务器持久化确认
type Producer struct {
	conf Config
	nc   *natsgo.Conn
	js   jetstream.JetStream
	once sync.Once
}

// NewProducer 创建 JetStream 生产者，流不存在时自动创建
func NewProducer(conf Config, clientID string) (*Producer, error) {
	conf.Normalize()
	ctx, cancel := context.WithTimeout(context.Background(), connectBudget(conf))
	defer cancel()
	nc, js, err := connect(ctx, conf, clientID)
	if err != nil {
		return nil, fmt.Errorf("create nats producer: %w", err)
	}
	return &Producer{conf: conf, nc: nc, js: js}, nil
}

// Publish 发布一条消息并等待 JetStream 确认；key 写入头部，供消费者读取
func (p *Producer) Publish(ctx context.Context, topic string, key string, value []byte, headers map[string]string) error {
	if p == nil || p.js == nil {
		return fmt.Errorf("producer is not initialized")
	}
	if topic == "" {
		return fmt.Errorf("topic is required")
	}
	msg := natsgo.NewMsg(p.conf.Subject(topic))
	msg.Data = value
	for k, v := range headers {
		msg.Header.Set(k, v)
	}
	msg.Header.Set(HeaderTopic, topic)
	if key != "" {
		msg.Header.Set(HeaderKey, key)
	}
	_, err := p.js.PublishMsg(ctx, msg)
	if errors.Is(err, jetstream.ErrNoStreamResponse) {
		// 流被删除或内存流随服务器重启丢失时重新创建后再发一次
		if ensureErr := ensureStream(ctx, p.js, p.conf.Stream); ensureErr != nil {
			return fmt.Errorf("publish message: %w", errors.Join(err, ensureErr))
		}
		_, err = p.js.PublishMsg(ctx, msg)
	}
	if err != nil {
		return fmt.Errorf("publish message: %w", err)
	}
	return nil
}

// Close 发送缓冲区中的数据后关闭连接
func (p *Producer) Close() {
	if p == nil || p.nc == nil {
		return
	}
	p.once.Do(func() {
		if err := p.nc.Drain(); err != nil {
			p.nc.Close()
		}
	})
}

func connectBudget(conf Config) time.Duration {
	if conf.ConnectTimeout > 0 {
		return 2*time.Duration(conf.ConnectTimeout)*time.Second + 5*time.Second
	}
	return 2*DefaultConnectTimeout + 5*time.Second
}
