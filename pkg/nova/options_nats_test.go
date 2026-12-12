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
	"testing"
	"time"

	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
)

func TestWithNATSGroupID(t *testing.T) {
	groupID := "test-group-id"
	opt := WithNATSGroupID(groupID)
	config := &NATSConfig{}
	opt(config)

	if config.GroupID != groupID {
		t.Errorf("expected GroupID to be '%s', got %s", groupID, config.GroupID)
	}
}

func TestWithNATSTopicPrefix(t *testing.T) {
	prefix := "test-prefix"
	opt := WithNATSTopicPrefix(prefix)
	config := &NATSConfig{}
	opt(config)

	if config.TopicPrefix != prefix {
		t.Errorf("expected TopicPrefix to be '%s', got %s", prefix, config.TopicPrefix)
	}
}

func TestWithNATSClientProgramName(t *testing.T) {
	opt := WithNATSClientProgramName("arcentra-agent")
	config := &NATSConfig{}
	opt(config)

	if config.ClientProgram != "arcentra-agent" {
		t.Errorf("expected ClientProgram to be 'arcentra-agent', got %s", config.ClientProgram)
	}
}

func TestWithNATSAutoCommit(t *testing.T) {
	tests := []struct {
		name       string
		autoCommit bool
		expected   bool
	}{
		{
			name:       "enable auto commit",
			autoCommit: true,
			expected:   true,
		},
		{
			name:       "disable auto commit",
			autoCommit: false,
			expected:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opt := WithNATSAutoCommit(tt.autoCommit)
			config := &NATSConfig{}
			opt(config)

			if config.AutoCommit != tt.expected {
				t.Errorf("expected AutoCommit to be %v, got %v", tt.expected, config.AutoCommit)
			}
		})
	}
}

func TestWithNATSAckWait(t *testing.T) {
	ackWait := 90 * time.Second
	opt := WithNATSAckWait(ackWait)
	config := &NATSConfig{}
	opt(config)

	if config.AckWait != ackWait {
		t.Errorf("expected AckWait to be %v, got %v", ackWait, config.AckWait)
	}
}

func TestWithNATSDelaySlots(t *testing.T) {
	count := 48
	duration := 30 * time.Minute
	opt := WithNATSDelaySlots(count, duration)
	config := &NATSConfig{}
	opt(config)

	if config.DelaySlotCount != count {
		t.Errorf("expected DelaySlotCount to be %d, got %d", count, config.DelaySlotCount)
	}
	if config.DelaySlotDuration != duration {
		t.Errorf("expected DelaySlotDuration to be %v, got %v", duration, config.DelaySlotDuration)
	}
}

func TestNewNATSConfig(t *testing.T) {
	conn := mqnats.Config{URL: "nats://localhost:4222", Username: "user", Password: "pass"}
	config := NewNATSConfig(conn)

	if config.Conn != conn {
		t.Errorf("expected Conn to be %+v, got %+v", conn, config.Conn)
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
}
