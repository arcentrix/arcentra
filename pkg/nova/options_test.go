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
	"testing"
	"time"

	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
)

func TestWithNATS(t *testing.T) {
	conn := mqnats.Config{URL: "nats://localhost:4222"}
	opt := WithNATS(conn, WithNATSGroupID("group"))
	config := &queueConfig{}
	opt(config)

	if config.Provider != QueueProviderNATS {
		t.Errorf("expected Provider to be QueueProviderNATS, got %v", config.Provider)
	}
	if config.natsConfig == nil {
		t.Fatal("expected natsConfig to be set")
	}
	if config.natsConfig.Conn.URL != "nats://localhost:4222" {
		t.Errorf("expected Conn.URL to be 'nats://localhost:4222', got %s", config.natsConfig.Conn.URL)
	}
	if config.natsConfig.GroupID != "group" {
		t.Errorf("expected NATS options to be applied, got GroupID %s", config.natsConfig.GroupID)
	}
}

func TestWithGroupID(t *testing.T) {
	groupID := "test-group"
	opt := WithGroupID(groupID)
	config := &queueConfig{}
	opt(config)

	if config.GroupID != groupID {
		t.Errorf("expected GroupID to be '%s', got %s", groupID, config.GroupID)
	}
}

func TestWithTopicPrefix(t *testing.T) {
	prefix := "test-prefix"
	opt := WithTopicPrefix(prefix)
	config := &queueConfig{}
	opt(config)

	if config.TopicPrefix != prefix {
		t.Errorf("expected TopicPrefix to be '%s', got %s", prefix, config.TopicPrefix)
	}
}

func TestWithDelaySlots(t *testing.T) {
	count := 48
	duration := 30 * time.Minute
	opt := WithDelaySlots(count, duration)
	config := &queueConfig{}
	opt(config)

	if config.DelaySlotCount != count {
		t.Errorf("expected DelaySlotCount to be %d, got %d", count, config.DelaySlotCount)
	}
	if config.DelaySlotDuration != duration {
		t.Errorf("expected DelaySlotDuration to be %v, got %v", duration, config.DelaySlotDuration)
	}
}

func TestWithTaskRecorder(t *testing.T) {
	recorder := &mockTaskRecorder{}
	opt := WithTaskRecorder(recorder)
	config := &queueConfig{}
	opt(config)

	if config.taskRecorder == nil {
		t.Error("expected taskRecorder to be set")
	}
	// Verify it's the same instance by type assertion
	if _, ok := config.taskRecorder.(*mockTaskRecorder); !ok {
		t.Error("expected taskRecorder to be *mockTaskRecorder")
	}
}

func TestWithMessageFormat(t *testing.T) {
	tests := []struct {
		name            string
		format          MessageFormat
		expectedFormat  MessageFormat
		shouldHaveCodec bool
	}{
		{
			name:            "JSON format",
			format:          MessageFormatJSON,
			expectedFormat:  MessageFormatJSON,
			shouldHaveCodec: true,
		},
		{
			name:            "Sonic format",
			format:          MessageFormatSonic,
			expectedFormat:  MessageFormatSonic,
			shouldHaveCodec: true,
		},
		{
			name:            "Blob format",
			format:          MessageFormatBlob,
			expectedFormat:  MessageFormatBlob,
			shouldHaveCodec: true,
		},
		{
			name:            "Protobuf format",
			format:          MessageFormatProtobuf,
			expectedFormat:  MessageFormatProtobuf,
			shouldHaveCodec: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opt := WithMessageFormat(tt.format)
			config := &queueConfig{}
			opt(config)

			if config.messageFormat != tt.expectedFormat {
				t.Errorf("expected messageFormat to be %s, got %s", tt.expectedFormat, config.messageFormat)
			}
			if tt.shouldHaveCodec && config.messageCodec == nil {
				t.Error("expected messageCodec to be set")
			}
			if config.messageCodec != nil && config.messageCodec.Format() != tt.expectedFormat {
				t.Errorf("expected codec format to be %s, got %s", tt.expectedFormat, config.messageCodec.Format())
			}
		})
	}
}

func TestWithMessageCodec(t *testing.T) {
	codec := NewJSONCodec()
	opt := WithMessageCodec(codec)
	config := &queueConfig{}
	opt(config)

	if config.messageCodec != codec {
		t.Error("expected messageCodec to be set")
	}
	if config.messageFormat != MessageFormatJSON {
		t.Errorf("expected messageFormat to be MessageFormatJSON, got %s", config.messageFormat)
	}
}

func TestWithMessageCodec_Nil(t *testing.T) {
	opt := WithMessageCodec(nil)
	config := &queueConfig{}
	opt(config)

	if config.messageCodec != nil {
		t.Error("expected messageCodec to be nil")
	}
}

// mockTaskRecorder is a mock implementation of TaskRecorder for testing
type mockTaskRecorder struct{}

func (m *mockTaskRecorder) Record(_ context.Context, _ *TaskRecord) error {
	return nil
}

func (m *mockTaskRecorder) UpdateStatus(_ context.Context, _ string, _ TaskStatus, _ error) error {
	return nil
}

func (m *mockTaskRecorder) Get(_ context.Context, _ string) (*TaskRecord, error) {
	return nil, nil
}

func (m *mockTaskRecorder) ListTaskRecords(_ context.Context, _ *TaskRecordFilter) ([]*TaskRecord, error) {
	return nil, nil
}

func (m *mockTaskRecorder) Delete(_ context.Context, _ string) error {
	return nil
}
