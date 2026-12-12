package executor

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arcentrix/arcentra/pkg/logstream"
	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
	"github.com/bytedance/sonic"
)

func TestReliableBuildLogsSurviveNATSServerOutage(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded NATS server restart")
	}
	srv := startTestNATSServer(t)
	conf := srv.config()
	pub, err := NewReliableNATSLogPublisher(conf, "durable-test", logstream.SpoolConfig{Directory: filepath.Join(t.TempDir(), "spool"), MaxDiskUsageMB: 1}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()

	srv.stop()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	event := BuildLogMessageFromEvent(EventContext{PipelineID: "pipeline", PipelineRunID: "run", JobRunID: "job", StepID: "step"}, "retained during broker outage", "stdout")
	if err = pub.Publish(ctx, event); err != nil {
		t.Fatalf("local durable acceptance failed: %v", err)
	}
	// 服务器不可用期间日志只能留在本地队列中
	deadline := time.Now().Add(10 * time.Second)
	for pub.LastError() == nil && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if pub.LastError() == nil {
		t.Fatal("delivery during the outage must be reported as unacknowledged")
	}
	srv.restart()

	consumer := newTestNATSConsumer(t, conf, buildLogsTopic)
	message := readTestNATSMessage(t, consumer, 20*time.Second)
	var got logstream.BuildLogMessage
	if err = sonic.Unmarshal(message.Value, &got); err != nil {
		t.Fatal(err)
	}
	if got.EventID != event.EventID || got.Content != event.Content || got.PipelineRunID != "run" || got.JobID != "job" {
		t.Fatalf("wrong replayed message: %+v", got)
	}
	if message.Key != event.BuildLogKey() {
		t.Fatalf("build log key must be kept for ordering, got %q", message.Key)
	}
	deadline = time.Now().Add(5 * time.Second)
	for pub.LastError() != nil && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if pub.LastError() != nil {
		t.Fatalf("delivery error must clear after acknowledgment: %v", pub.LastError())
	}
}

func TestReliableNATSLogPublisherRejectsUnreachableServer(t *testing.T) {
	_, err := NewReliableNATSLogPublisher(mqnats.Config{URL: "nats://127.0.0.1:1", ConnectTimeout: 1}, "durable-test", logstream.SpoolConfig{Directory: filepath.Join(t.TempDir(), "spool"), MaxDiskUsageMB: 1}, "")
	if err == nil || !strings.Contains(err.Error(), "create nats log producer") {
		t.Fatalf("unreachable server must fail startup, got %v", err)
	}
}
