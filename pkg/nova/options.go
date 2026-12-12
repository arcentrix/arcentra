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
	"time"

	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
)

// QueueOption is the interface for queue configuration options
type QueueOption func(*queueConfig)

type queueConfig struct {
	Provider          QueueProvider
	GroupID           string
	TopicPrefix       string
	DelaySlotCount    int
	DelaySlotDuration time.Duration
	AutoCommit        bool
	AckWait           time.Duration
	// Message format configuration
	messageFormat MessageFormat
	messageCodec  MessageCodec
	// Broker-specific configuration
	natsConfig *NATSConfig
	// Task recorder (optional)
	taskRecorder TaskRecorder
}

// WithNATS 使用 NATS JetStream 作为 broker
func WithNATS(conn mqnats.Config, opts ...NATSOption) QueueOption {
	return func(c *queueConfig) {
		c.Provider = QueueProviderNATS
		c.natsConfig = NewNATSConfig(conn, opts...)
	}
}

// WithGroupID sets the consumer group ID
func WithGroupID(groupID string) QueueOption {
	return func(c *queueConfig) {
		c.GroupID = groupID
	}
}

// WithTopicPrefix sets the topic prefix
func WithTopicPrefix(prefix string) QueueOption {
	return func(c *queueConfig) {
		c.TopicPrefix = prefix
	}
}

// WithDelaySlots sets the delay slot configuration
func WithDelaySlots(count int, duration time.Duration) QueueOption {
	return func(c *queueConfig) {
		c.DelaySlotCount = count
		c.DelaySlotDuration = duration
	}
}

// WithTaskRecorder sets the task recorder
func WithTaskRecorder(recorder TaskRecorder) QueueOption {
	return func(c *queueConfig) {
		c.taskRecorder = recorder
	}
}

// WithMessageFormat sets the message format
func WithMessageFormat(format MessageFormat) QueueOption {
	return func(c *queueConfig) {
		c.messageFormat = format
		codec, err := NewMessageCodec(format)
		if err == nil {
			c.messageCodec = codec
		}
	}
}

// WithMessageCodec sets the message codec
func WithMessageCodec(codec MessageCodec) QueueOption {
	return func(c *queueConfig) {
		c.messageCodec = codec
		if codec != nil {
			c.messageFormat = codec.Format()
		}
	}
}

// Broker 专属选项定义在 options_nats.go
