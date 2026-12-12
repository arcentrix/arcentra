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

// Package nats 封装 NATS JetStream，为任务队列、构建日志和事件提供持久化的发布与消费
package nats

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/arcentrix/arcentra/pkg/mq"
	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

const (
	// DefaultStreamName 默认的 JetStream 流名称
	DefaultStreamName = "ARCENTRA"
	// DefaultSubjectPrefix 默认的主题前缀，流覆盖 <prefix>.>
	DefaultSubjectPrefix = "arcentra"
	// DefaultMaxAgeHours 默认消息保留时长（小时）
	DefaultMaxAgeHours = 168
	// DefaultConnectTimeout 默认连接超时
	DefaultConnectTimeout = 5 * time.Second

	// HeaderKey 保存消息业务键的头部名称
	HeaderKey = "Arcentra-Key"
	// HeaderTopic 保存原始主题名称的头部名称
	HeaderTopic = "Arcentra-Topic"
)

// ErrTimeout 表示在等待时间内没有可读消息
var ErrTimeout = errors.New("nats: no message available before timeout")

// Config 表示 NATS 连接与 JetStream 流配置
type Config struct {
	// URL 为服务器地址，多个地址用逗号分隔，例如 nats://127.0.0.1:4222
	URL string `mapstructure:"url"`
	// Username 与 Password 用于用户名密码认证
	Username string `mapstructure:"username"`
	Password string `mapstructure:"password"`
	// Token 用于令牌认证
	Token string `mapstructure:"token"`
	// CredsFile 为 NATS 凭据文件（JWT + NKey）路径
	CredsFile string `mapstructure:"credsFile"`
	// NKeySeedFile 为 NKey 种子文件路径
	NKeySeedFile string `mapstructure:"nkeySeedFile"`
	// ConnectTimeout 为连接超时（秒），0 表示默认 5 秒
	ConnectTimeout int `mapstructure:"connectTimeout"`
	// TLS 为可选的 TLS 配置
	TLS TLSConfig `mapstructure:"tls"`
	// Stream 为 JetStream 流配置
	Stream StreamConfig `mapstructure:"stream"`
}

// TLSConfig 表示 NATS 客户端 TLS 配置
type TLSConfig struct {
	CaFile   string `mapstructure:"caFile"`
	CertFile string `mapstructure:"certFile"`
	KeyFile  string `mapstructure:"keyFile"`
}

// StreamConfig 表示 JetStream 流配置，流不存在时按此创建，已存在时沿用服务器上的配置
type StreamConfig struct {
	// Name 为流名称，默认 ARCENTRA
	Name string `mapstructure:"name"`
	// SubjectPrefix 为主题前缀，默认 arcentra
	SubjectPrefix string `mapstructure:"subjectPrefix"`
	// MaxAgeHours 为消息保留小时数，默认 168，负数表示不限
	MaxAgeHours int `mapstructure:"maxAgeHours"`
	// MaxBytesMB 为流的最大容量（MB），0 表示不限
	MaxBytesMB int64 `mapstructure:"maxBytesMB"`
	// Replicas 为副本数，默认 1
	Replicas int `mapstructure:"replicas"`
	// Storage 为存储类型：file 或 memory，默认 file
	Storage string `mapstructure:"storage"`
}

// Enabled 判断是否配置了 NATS
func (c Config) Enabled() bool {
	return strings.TrimSpace(c.URL) != ""
}

// Normalize 为空字段填充默认值
func (c *Config) Normalize() {
	c.URL = strings.TrimSpace(c.URL)
	if strings.TrimSpace(c.Stream.Name) == "" {
		c.Stream.Name = DefaultStreamName
	}
	c.Stream.SubjectPrefix = strings.Trim(strings.TrimSpace(c.Stream.SubjectPrefix), ".")
	if c.Stream.SubjectPrefix == "" {
		c.Stream.SubjectPrefix = DefaultSubjectPrefix
	}
	if c.Stream.MaxAgeHours == 0 {
		c.Stream.MaxAgeHours = DefaultMaxAgeHours
	}
	if c.Stream.Replicas <= 0 {
		c.Stream.Replicas = 1
	}
	if strings.TrimSpace(c.Stream.Storage) == "" {
		c.Stream.Storage = "file"
	}
}

// Subject 返回主题在 NATS 中对应的 subject
func (c Config) Subject(topic string) string {
	prefix := strings.Trim(strings.TrimSpace(c.Stream.SubjectPrefix), ".")
	if prefix == "" {
		prefix = DefaultSubjectPrefix
	}
	return prefix + "." + sanitizeToken(topic)
}

// sanitizeToken 把主题转换成合法的 subject 片段：保留字母、数字、下划线、横线和点，其余替换为下划线
func sanitizeToken(topic string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(topic) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	parts := strings.Split(b.String(), ".")
	kept := parts[:0]
	for _, part := range parts {
		if part != "" {
			kept = append(kept, part)
		}
	}
	if len(kept) == 0 {
		return "_"
	}
	return strings.Join(kept, ".")
}

// sanitizeName 把消费组名称转换成合法的 durable 名称
func sanitizeName(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return b.String()
}

// connect 建立 NATS 连接并确保 JetStream 流存在
func connect(ctx context.Context, conf Config, clientID string) (*natsgo.Conn, jetstream.JetStream, error) {
	if err := mq.RequireNonEmpty("url", strings.TrimSpace(conf.URL)); err != nil {
		return nil, nil, err
	}
	if err := mq.RequireNonEmpty("clientId", strings.TrimSpace(clientID)); err != nil {
		return nil, nil, err
	}
	conf.Normalize()
	opts, err := connectOptions(conf, clientID)
	if err != nil {
		return nil, nil, err
	}
	nc, err := natsgo.Connect(conf.URL, opts...)
	if err != nil {
		return nil, nil, fmt.Errorf("connect nats: %w", err)
	}
	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, nil, fmt.Errorf("create jetstream context: %w", err)
	}
	if err := ensureStream(ctx, js, conf.Stream); err != nil {
		nc.Close()
		return nil, nil, err
	}
	return nc, js, nil
}

func connectOptions(conf Config, clientID string) ([]natsgo.Option, error) {
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		hostname = "unknown"
	}
	timeout := DefaultConnectTimeout
	if conf.ConnectTimeout > 0 {
		timeout = time.Duration(conf.ConnectTimeout) * time.Second
	}
	opts := []natsgo.Option{
		natsgo.Name(fmt.Sprintf("%s@%s", clientID, hostname)),
		natsgo.Timeout(timeout),
		natsgo.MaxReconnects(-1),
		natsgo.RetryOnFailedConnect(false),
	}
	if conf.Username != "" || conf.Password != "" {
		opts = append(opts, natsgo.UserInfo(conf.Username, conf.Password))
	}
	if conf.Token != "" {
		opts = append(opts, natsgo.Token(conf.Token))
	}
	if conf.CredsFile != "" {
		opts = append(opts, natsgo.UserCredentials(conf.CredsFile))
	}
	if conf.NKeySeedFile != "" {
		nkeyOpt, err := natsgo.NkeyOptionFromSeed(conf.NKeySeedFile)
		if err != nil {
			return nil, fmt.Errorf("load nats nkey seed: %w", err)
		}
		opts = append(opts, nkeyOpt)
	}
	tlsConf, err := buildTLSConfig(conf.TLS)
	if err != nil {
		return nil, err
	}
	if tlsConf != nil {
		opts = append(opts, natsgo.Secure(tlsConf))
	}
	return opts, nil
}

func buildTLSConfig(conf TLSConfig) (*tls.Config, error) {
	if conf.CaFile == "" && conf.CertFile == "" && conf.KeyFile == "" {
		return nil, nil
	}
	tlsConf := &tls.Config{MinVersion: tls.VersionTLS12}
	if conf.CaFile != "" {
		pem, err := os.ReadFile(conf.CaFile)
		if err != nil {
			return nil, fmt.Errorf("read nats tls ca file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("nats tls ca file contains no certificates")
		}
		tlsConf.RootCAs = pool
	}
	if conf.CertFile != "" || conf.KeyFile != "" {
		if conf.CertFile == "" || conf.KeyFile == "" {
			return nil, fmt.Errorf("nats tls certFile and keyFile must be set together")
		}
		cert, err := tls.LoadX509KeyPair(conf.CertFile, conf.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("load nats tls client certificate: %w", err)
		}
		tlsConf.Certificates = []tls.Certificate{cert}
	}
	return tlsConf, nil
}

// ensureStream 流不存在时创建，已存在时不修改，避免多个进程的配置互相覆盖
func ensureStream(ctx context.Context, js jetstream.JetStream, conf StreamConfig) error {
	if _, err := js.Stream(ctx, conf.Name); err == nil {
		return nil
	} else if !errors.Is(err, jetstream.ErrStreamNotFound) {
		return fmt.Errorf("lookup nats stream %s: %w", conf.Name, err)
	}
	storage := jetstream.FileStorage
	if strings.EqualFold(conf.Storage, "memory") {
		storage = jetstream.MemoryStorage
	}
	streamConf := jetstream.StreamConfig{
		Name:      conf.Name,
		Subjects:  []string{conf.SubjectPrefix + ".>"},
		Retention: jetstream.LimitsPolicy,
		Storage:   storage,
		Replicas:  conf.Replicas,
		Discard:   jetstream.DiscardOld,
	}
	if conf.MaxAgeHours > 0 {
		streamConf.MaxAge = time.Duration(conf.MaxAgeHours) * time.Hour
	}
	if conf.MaxBytesMB > 0 {
		streamConf.MaxBytes = conf.MaxBytesMB * 1024 * 1024
	}
	if _, err := js.CreateStream(ctx, streamConf); err != nil && !errors.Is(err, jetstream.ErrStreamNameAlreadyInUse) {
		return fmt.Errorf("create nats stream %s: %w", conf.Name, err)
	}
	return nil
}
