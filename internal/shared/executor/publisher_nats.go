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

package executor

import (
	"context"
	"fmt"

	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
	"github.com/bytedance/sonic"
)

// NATSPublisher 把 CloudEvents 发布到固定的 NATS 主题
type NATSPublisher struct {
	producer *mqnats.Producer
	topic    string
}

// NewNATSPublisher 创建发布到固定主题的 NATSPublisher
func NewNATSPublisher(conf mqnats.Config, programName string, topic string) (*NATSPublisher, error) {
	if topic == "" {
		return nil, fmt.Errorf("nats topic is required")
	}
	producer, err := mqnats.NewProducer(conf, programName)
	if err != nil {
		return nil, err
	}
	return &NATSPublisher{
		producer: producer,
		topic:    topic,
	}, nil
}

// Publish 发布事件
func (p *NATSPublisher) Publish(ctx context.Context, event map[string]any) error {
	if p == nil || p.producer == nil {
		return fmt.Errorf("nats publisher is not initialized")
	}
	payload, err := sonic.Marshal(event)
	if err != nil {
		return fmt.Errorf("marshal event: %w", err)
	}
	eventID := ""
	if value, ok := event["id"].(string); ok {
		eventID = value
	}
	return p.producer.Publish(ctx, p.topic, eventID, payload, nil)
}

// Close 关闭发布者
func (p *NATSPublisher) Close() error {
	if p == nil || p.producer == nil {
		return nil
	}
	p.producer.Close()
	return nil
}

// NATSTopicPublisher 按事件类型把 CloudEvents 发布到不同的 NATS 主题
type NATSTopicPublisher struct {
	producer      *mqnats.Producer
	topicResolver func(event map[string]any) string
}

// NewNATSTopicPublisher 创建按事件解析主题的 NATSTopicPublisher
func NewNATSTopicPublisher(conf mqnats.Config,
	programName string,
	resolver func(event map[string]any) string,
) (*NATSTopicPublisher, error) {
	if resolver == nil {
		return nil, fmt.Errorf("topic resolver is required")
	}
	producer, err := mqnats.NewProducer(conf, programName)
	if err != nil {
		return nil, err
	}
	return &NATSTopicPublisher{
		producer:      producer,
		topicResolver: resolver,
	}, nil
}

// Publish 发布事件
func (p *NATSTopicPublisher) Publish(ctx context.Context, event map[string]any) error {
	if p == nil || p.producer == nil {
		return fmt.Errorf("nats publisher is not initialized")
	}
	topic := p.topicResolver(event)
	if topic == "" {
		return fmt.Errorf("nats topic is required")
	}
	payload, err := sonic.Marshal(event)
	if err != nil {
		return fmt.Errorf("marshal event: %w", err)
	}
	return p.producer.Publish(ctx, topic, buildEventKey(event), payload, nil)
}

// Close 关闭发布者
func (p *NATSTopicPublisher) Close() error {
	if p == nil || p.producer == nil {
		return nil
	}
	p.producer.Close()
	return nil
}

func buildEventKey(event map[string]any) string {
	if value, ok := event["subject"].(string); ok && value != "" {
		return value
	}
	if value, ok := event["id"].(string); ok {
		return value
	}
	return ""
}
