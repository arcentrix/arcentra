// Copyright 2026 Arcentra Authors.
// SPDX-License-Identifier: Apache-2.0

package executor

import (
	"errors"
	"net"
	"testing"
	"time"

	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
	"github.com/nats-io/nats-server/v2/server"
)

// testNATSServer 是可在同一端口和存储目录上重启的内嵌 JetStream 服务器
type testNATSServer struct {
	t        *testing.T
	port     int
	storeDir string
	srv      *server.Server
}

// startTestNATSServer 启动开启 JetStream 的内嵌 NATS 服务器，测试结束时自动关闭
func startTestNATSServer(t *testing.T) *testNATSServer {
	t.Helper()
	s := &testNATSServer{t: t, port: -1, storeDir: t.TempDir()}
	s.start()
	s.port = s.srv.Addr().(*net.TCPAddr).Port
	t.Cleanup(s.stop)
	return s
}

func (s *testNATSServer) start() {
	s.t.Helper()
	srv, err := server.NewServer(&server.Options{
		Host:      "127.0.0.1",
		Port:      s.port,
		JetStream: true,
		StoreDir:  s.storeDir,
		NoLog:     true,
		NoSigs:    true,
	})
	if err != nil {
		s.t.Fatalf("create nats server: %v", err)
	}
	srv.Start()
	if !srv.ReadyForConnections(10 * time.Second) {
		s.t.Fatal("nats server not ready")
	}
	s.srv = srv
}

// stop 关闭服务器，文件存储中的流数据保留到下一次 restart
func (s *testNATSServer) stop() {
	if s.srv != nil {
		s.srv.Shutdown()
		s.srv.WaitForShutdown()
		s.srv = nil
	}
}

// restart 在相同端口和存储目录上重新启动服务器
func (s *testNATSServer) restart() {
	s.t.Helper()
	s.stop()
	s.start()
}

// config 返回连接该服务器的 NATS 配置，使用文件存储以便重启后保留消息
func (s *testNATSServer) config() mqnats.Config {
	return mqnats.Config{URL: s.srv.ClientURL(), Stream: mqnats.StreamConfig{Name: "EXECUTOR_TEST", SubjectPrefix: "executortest"}}
}

// readTestNATSMessage 在等待时间内读取一条消息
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

// newTestNATSConsumer 创建从最早位置读取指定主题的消费者
func newTestNATSConsumer(t *testing.T, conf mqnats.Config, topics ...string) *mqnats.Consumer {
	t.Helper()
	consumer, err := mqnats.NewConsumer(conf, "executor-test-reader")
	if err != nil {
		t.Fatalf("new nats consumer: %v", err)
	}
	t.Cleanup(func() { _ = consumer.Close() })
	if err := consumer.Subscribe(topics); err != nil {
		t.Fatalf("subscribe %v: %v", topics, err)
	}
	return consumer
}
