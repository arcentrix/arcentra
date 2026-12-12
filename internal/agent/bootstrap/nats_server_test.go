// Copyright 2026 Arcentra Authors.
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"testing"
	"time"

	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
	"github.com/nats-io/nats-server/v2/server"
)

// startEnrollmentNATSServer 启动开启 JetStream 的内嵌 NATS 服务器，测试结束时自动关闭
func startEnrollmentNATSServer(t *testing.T) mqnats.Config {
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
	return mqnats.Config{URL: srv.ClientURL()}
}
