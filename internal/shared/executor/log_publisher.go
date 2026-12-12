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

package executor

import (
	"context"
	"fmt"
	"time"

	"github.com/arcentrix/arcentra/pkg/logstream"
	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
	"github.com/bytedance/sonic"
	"github.com/google/uuid"
)

const buildLogsTopic = "BUILD_LOGS"

// LogPublisher publishes build logs.
type LogPublisher interface {
	Publish(ctx context.Context, msg *logstream.BuildLogMessage) error
}

// NATSLogPublisher 把构建日志发布到 NATS
type NATSLogPublisher struct {
	producer *mqnats.Producer
}

// NewNATSLogPublisher 用 NATS 配置创建构建日志发布者
func NewNATSLogPublisher(cfg mqnats.Config, clientID string) (*NATSLogPublisher, error) {
	producer, err := mqnats.NewProducer(cfg, clientID)
	if err != nil {
		return nil, fmt.Errorf("create nats log producer: %w", err)
	}
	return &NATSLogPublisher{producer: producer}, nil
}

// Publish 发布一条构建日志，等待 JetStream 持久化确认
func (p *NATSLogPublisher) Publish(ctx context.Context, msg *logstream.BuildLogMessage) error {
	if p == nil || p.producer == nil || msg == nil {
		return fmt.Errorf("build log producer and message are required")
	}
	payload, err := sonic.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal build log message: %w", err)
	}
	return p.producer.Publish(ctx, buildLogsTopic, msg.BuildLogKey(), payload, nil)
}

// Close 关闭 NATS 生产者
func (p *NATSLogPublisher) Close() {
	if p == nil || p.producer == nil {
		return
	}
	p.producer.Close()
}

// BuildLogMessageFromEvent builds a build log message from EventContext.
func BuildLogMessageFromEvent(ctx EventContext, content, stream string) *logstream.BuildLogMessage {
	return &logstream.BuildLogMessage{
		EventID:       uuid.NewString(),
		PipelineID:    ctx.PipelineID,
		PipelineRunID: ctx.PipelineRunID,
		JobID:         ctx.JobRunID,
		StepName:      ctx.StepName,
		StepRunID:     ctx.StepID,
		PluginName:    ctx.PluginName,
		AgentID:       ctx.AgentID,
		Timestamp:     time.Now().Unix(),
		LineNumber:    0,
		Level:         "info",
		Stream:        stream,
		Content:       content,
	}
}
