// Copyright 2026 Arcentra Authors.
// SPDX-License-Identifier: Apache-2.0

package taskqueue

import (
	"context"
	"strings"
	"testing"
	"time"

	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
	"github.com/nats-io/nats-server/v2/server"
	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// startTestNATSServer 启动开启 JetStream 的内嵌 NATS 服务器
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
	return mqnats.Config{URL: srv.ClientURL()}
}

// natsDurableName 与生产消费者一致地把消费组名称转换为 JetStream durable 名称
func natsDurableName(group string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(group) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return b.String()
}

// connectTestJetStream 按配置连接 NATS 并返回 JetStream 上下文
func connectTestJetStream(conf mqnats.Config) (*natsgo.Conn, jetstream.JetStream, error) {
	var opts []natsgo.Option
	if conf.Username != "" || conf.Password != "" {
		opts = append(opts, natsgo.UserInfo(conf.Username, conf.Password))
	}
	if conf.Token != "" {
		opts = append(opts, natsgo.Token(conf.Token))
	}
	nc, err := natsgo.Connect(conf.URL, opts...)
	if err != nil {
		return nil, nil, err
	}
	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, nil, err
	}
	return nc, js, nil
}

// natsConsumerInfo 读取消费组的 JetStream 消费者状态，用于证明任务已确认
func natsConsumerInfo(ctx context.Context, conf mqnats.Config, group string) (*jetstream.ConsumerInfo, error) {
	conf.Normalize()
	nc, js, err := connectTestJetStream(conf)
	if err != nil {
		return nil, err
	}
	defer nc.Close()
	consumer, err := js.Consumer(ctx, conf.Stream.Name, natsDurableName(group))
	if err != nil {
		return nil, err
	}
	return consumer.Info(ctx)
}

// natsGroupCommitted 判断消费组的全部投递都已确认，且至少确认了 minimum 次投递
func natsGroupCommitted(ctx context.Context, conf mqnats.Config, group string, minimum uint64) bool {
	info, err := natsConsumerInfo(ctx, conf, group)
	return err == nil && info.NumAckPending == 0 && info.NumPending == 0 && info.AckFloor.Consumer >= minimum
}

// natsTopicState 返回主题在流中的消息数量和最后一条消息的流序号，用于核对最终发布位置
func natsTopicState(ctx context.Context, conf mqnats.Config, topic string) (count, lastSequence uint64, err error) {
	conf.Normalize()
	nc, js, err := connectTestJetStream(conf)
	if err != nil {
		return 0, 0, err
	}
	defer nc.Close()
	stream, err := js.Stream(ctx, conf.Stream.Name)
	if err != nil {
		return 0, 0, err
	}
	subject := conf.Subject(topic)
	info, err := stream.Info(ctx, jetstream.WithSubjectFilter(subject))
	if err != nil {
		return 0, 0, err
	}
	count = info.State.Subjects[subject]
	if count == 0 {
		return 0, 0, nil
	}
	last, err := stream.GetLastMsgForSubject(ctx, subject)
	if err != nil {
		return 0, 0, err
	}
	return count, last.Sequence, nil
}
