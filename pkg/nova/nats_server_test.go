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
	"errors"
	"testing"
	"time"

	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
	"github.com/nats-io/nats-server/v2/server"
)

// startTestNATSServer 启动开启 JetStream 的内嵌 NATS 服务器并返回连接配置
func startTestNATSServer(t *testing.T) mqnats.Config {
	t.Helper()
	srv, err := server.NewServer(&server.Options{
		Host:      "127.0.0.1",
		Port:      -1,
		JetStream: true,
		StoreDir:  t.TempDir(),
		NoLog:     true,
		NoSigs:    true,
	})
	if err != nil {
		t.Fatalf("create nats server: %v", err)
	}
	srv.Start()
	if !srv.ReadyForConnections(10 * time.Second) {
		t.Fatal("nats server not ready")
	}
	t.Cleanup(srv.Shutdown)
	return mqnats.Config{URL: srv.ClientURL(), Stream: mqnats.StreamConfig{Name: "NOVA_TEST", SubjectPrefix: "novatest", Storage: "memory"}}
}

// readTestNATSMessage 在等待时间内从消费者读取一条消息
func readTestNATSMessage(t *testing.T, consumer *mqnats.Consumer, wait time.Duration) *mqnats.Message {
	t.Helper()
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		msg, err := consumer.ReadMessage(200 * time.Millisecond)
		if errors.Is(err, mqnats.ErrTimeout) {
			continue
		}
		if err != nil {
			t.Fatalf("read nats message: %v", err)
		}
		return msg
	}
	t.Fatal("timed out waiting for nats message")
	return nil
}

// newTestNATSConsumer 创建订阅指定主题的消费者，测试结束时自动关闭
func newTestNATSConsumer(t *testing.T, conf mqnats.Config, clientID string, topics []string, opts ...mqnats.ConsumerOption) *mqnats.Consumer {
	t.Helper()
	consumer, err := mqnats.NewConsumer(conf, clientID, opts...)
	if err != nil {
		t.Fatalf("new nats consumer: %v", err)
	}
	t.Cleanup(func() { _ = consumer.Close() })
	if err := consumer.Subscribe(topics); err != nil {
		t.Fatalf("subscribe %v: %v", topics, err)
	}
	return consumer
}
