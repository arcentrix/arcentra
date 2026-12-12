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

import "time"

// NATSOption 定义 NATS 专属配置项
type NATSOption func(*NATSConfig)

// WithNATSClientProgramName 设置客户端程序名，也是未指定消费组时的默认消费组
func WithNATSClientProgramName(programName string) NATSOption {
	return func(c *NATSConfig) {
		c.ClientProgram = programName
	}
}

// WithNATSGroupID 设置消费组名称
func WithNATSGroupID(groupID string) NATSOption {
	return func(c *NATSConfig) {
		c.GroupID = groupID
	}
}

// WithNATSTopicPrefix 设置主题前缀
func WithNATSTopicPrefix(prefix string) NATSOption {
	return func(c *NATSConfig) {
		c.TopicPrefix = prefix
	}
}

// WithNATSAutoCommit 设置是否读到消息即确认
func WithNATSAutoCommit(autoCommit bool) NATSOption {
	return func(c *NATSConfig) {
		c.AutoCommit = autoCommit
	}
}

// WithNATSAckWait 设置确认超时；处理中的消息会定期续期
func WithNATSAckWait(ackWait time.Duration) NATSOption {
	return func(c *NATSConfig) {
		c.AckWait = ackWait
	}
}

// WithNATSDelaySlots 设置延迟主题的分片数量和每片时长
func WithNATSDelaySlots(count int, duration time.Duration) NATSOption {
	return func(c *NATSConfig) {
		c.DelaySlotCount = count
		c.DelaySlotDuration = duration
	}
}
