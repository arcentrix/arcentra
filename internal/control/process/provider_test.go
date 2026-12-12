// Copyright 2026 Arcentra Authors.
// SPDX-License-Identifier: Apache-2.0

package process

import (
	"errors"
	"strings"
	"testing"

	"github.com/arcentrix/arcentra/internal/control/config"
	"github.com/arcentrix/arcentra/internal/control/service"
	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
	"github.com/arcentrix/arcentra/pkg/nova"
)

// unreachableNATSConfigWithSecrets 返回连接必然失败且带有可识别凭据的 NATS 配置
func unreachableNATSConfigWithSecrets(canary string) mqnats.Config {
	return mqnats.Config{
		URL:            "nats://" + canary + "_USER:" + canary + "_URL_PASSWORD@127.0.0.1:1",
		Username:       canary + "_USERNAME",
		Password:       canary + "_PASSWORD",
		Token:          canary + "_TOKEN",
		ConnectTimeout: 1,
	}
}

func TestProvideTaskQueueProducerRejectsInvalidTransport(t *testing.T) {
	for _, tc := range []struct{ format, codec, field string }{
		{"protobuf", "protobuf", "messageFormat"},
		{"blob", "json", "messageFormat"},
		{"typo", "sonic", "messageFormat"},
		{"sonic", "protobuf", "messageCodec"},
		{"json", "blob", "messageCodec"},
		{"json", "typo", "messageCodec"},
	} {
		t.Run(tc.format+"/"+tc.codec, func(t *testing.T) {
			conf := &config.AppConfig{TaskQueue: nova.TaskQueueConfig{MessageFormat: tc.format, MessageCodec: tc.codec}}
			conf.MessageQueue.NATS.URL = "nats://127.0.0.1:4222"
			queue, err := ProvideTaskQueueProducer(conf, nil)
			if queue != nil || err == nil || !strings.Contains(err.Error(), "taskQueue."+tc.field) {
				t.Fatalf("invalid transport silently accepted: queue=%v err=%v", queue, err)
			}
		})
	}
}

func TestProvideTaskQueueProducerPreservesUnconfiguredLocalMode(t *testing.T) {
	conf := &config.AppConfig{TaskQueue: nova.TaskQueueConfig{MessageFormat: "protobuf", MessageCodec: "typo"}}
	queue, err := ProvideTaskQueueProducer(conf, nil)
	if queue != nil || err != nil {
		t.Fatalf("unconfigured NATS must remain local-only: queue=%v err=%v", queue, err)
	}
}

func TestProvideTaskQueueProducerPropagatesBrokerInitializationError(t *testing.T) {
	for _, format := range []string{"", "json", "sonic", " SONIC "} {
		t.Run(format, func(t *testing.T) {
			conf := &config.AppConfig{TaskQueue: nova.TaskQueueConfig{MessageFormat: format}}
			conf.MessageQueue.NATS = unreachableNATSConfigWithSecrets("CANARY_BROKER")
			queue, err := ProvideTaskQueueProducer(conf, nil)
			if queue != nil || err == nil || !strings.Contains(err.Error(), "create control task queue producer") || errors.Unwrap(err) == nil {
				t.Fatalf("configured NATS silently downgraded: queue=%v err=%v", queue, err)
			}
			if strings.Contains(err.Error(), "CANARY_BROKER") {
				t.Fatalf("startup error exposed broker settings")
			}
		})
	}
}

func TestProvideEngineNATSStartupErrorDoesNotExposeBrokerSettings(t *testing.T) {
	conf := &config.AppConfig{}
	conf.MessageQueue.NATS = unreachableNATSConfigWithSecrets("CANARY_PRIVATE")
	engine, err := ProvideEngine(nil, nil, nil, nil, nil, conf, &service.Services{})
	if engine != nil || err == nil || !strings.Contains(err.Error(), "create control NATS log publisher") || strings.Contains(err.Error(), "CANARY_PRIVATE") || errors.Unwrap(err) == nil {
		t.Fatalf("unsafe or missing NATS log startup error: engine=%v err=%v", engine, err)
	}
}
