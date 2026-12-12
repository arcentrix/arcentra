# Nova 任务队列

Nova 是一个基于 NATS JetStream 的 Go 任务队列库。

## 特性

- **NATS JetStream 代理**：消息持久化、显式确认、重投和消费组内竞争消费
- **延迟任务**：内置支持定时和延迟任务执行
- **优先级队列**：支持高、中、低优先级任务队列
- **批量处理**：高效的批量处理，支持可配置的聚合器
- **消息格式**：支持 JSON、Blob、Protobuf 和 Sonic 消息格式
- **任务记录**：可选的基于 MySQL 的任务状态跟踪
- **灵活配置**：使用选项模式实现清晰且可扩展的配置
- **线程安全**：完全并发安全的实现

## 代理

`QueueProviderNATS`（`"nats"`）是唯一的提供方。连接由 `pkg/mq/nats` 中的 `mqnats.Config`
描述，支持用户名密码、令牌、NKey 种子文件、凭据文件和 TLS。

使用 JetStream（而不是核心 NATS），是因为任务必须在重启后仍然保留：

- 所有主题位于同一个流中（默认 `ARCENTRA`，subject 为 `arcentra.>`，文件存储，保留 168 小时）。
  流不存在时会在首次使用时创建。
- 主题映射为 subject `<subjectPrefix>.<topic>`，subject 中不合法的字符替换为 `_`。
- 消费组映射为 durable 拉取消费者：同一消费组的实例共享（竞争消费）消息。
- 处理成功后才显式确认消息。未确认的消息在确认超时（默认 30 秒）后重投；处理中的消息会定期发送
  in-progress 确认续期，长任务在运行期间不会被重投。
- 处理失败会重试；无法解码的消息转入 `<prefix>_DEAD_LETTER` 后再确认。

## 安装

```bash
go get github.com/arcentrix/arcentra/pkg/nova
```

## 快速开始

### NATS 基础使用

```go
package main

import (
    "context"
    "fmt"

    mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
    "github.com/arcentrix/arcentra/pkg/nova"
)

func main() {
    // 使用 NATS JetStream 创建任务队列（服务端用 `nats-server -js` 启动）
    queue, err := nova.NewTaskQueue(
        nova.WithNATS(mqnats.Config{URL: "nats://127.0.0.1:4222"}),
        nova.WithGroupID("my-group"),
        nova.WithTopicPrefix("myapp"),
    )
    if err != nil {
        panic(err)
    }
    defer queue.Stop()

    // 入队一个任务
    result, err := queue.Enqueue(&nova.Task{
        Type:    "email",
        Payload: []byte("send email"),
    }, nova.PriorityOpt(nova.PriorityHigh))
    if err != nil {
        panic(err)
    }
    fmt.Printf("任务已入队: %s\n", result.ID)

    // 启动消费者
    err = queue.Start(nova.HandlerFunc(func(ctx context.Context, task *nova.Task) error {
        // 处理任务
        fmt.Printf("正在处理任务: %s\n", task.Type)
        return nil
    }))
    if err != nil {
        panic(err)
    }

    // 保持运行
    select {}
}
```

## 详细使用

### 1. 使用 NATS（基础配置）

```go
queue, err := nova.NewTaskQueue(
    nova.WithNATS(mqnats.Config{URL: "nats://127.0.0.1:4222"}),
    nova.WithGroupID("my-group"),
    nova.WithTopicPrefix("myapp"),
)
if err != nil {
    panic(err)
}
defer queue.Stop()

// 入队一个延迟任务
queue.Enqueue(&nova.Task{
    Type:    "email",
    Payload: []byte("send email"),
},
    nova.PriorityOpt(nova.PriorityHigh),
    nova.ProcessIn(5*time.Minute), // 5 分钟后执行
)

// 启动消费者
queue.Start(nova.HandlerFunc(func(ctx context.Context, task *nova.Task) error {
    // 处理任务
    return nil
}))
```

### 2. 使用 NATS（完整配置）

```go
conn := mqnats.Config{
    URL:            "nats://nats-1:4222,nats://nats-2:4222", // 多个地址用逗号分隔
    ConnectTimeout: 5,                                       // 秒
    // 认证（任选其一）
    Username: "username",
    Password: "password",
    // Token:        "token",
    // CredsFile:    "/path/to/user.creds",
    // NKeySeedFile: "/path/to/user.nk",
    TLS: mqnats.TLSConfig{
        CaFile:   "/path/to/ca.pem",
        CertFile: "/path/to/cert.pem",
        KeyFile:  "/path/to/key.pem",
    },
    Stream: mqnats.StreamConfig{
        Name:          "ARCENTRA",
        SubjectPrefix: "arcentra",
        MaxAgeHours:   168,
        MaxBytesMB:    0, // 不限
        Replicas:      1,
        Storage:       "file",
    },
}

queue, err := nova.NewTaskQueue(
    nova.WithNATS(conn,
        nova.WithNATSClientProgramName("my-service"),
        nova.WithNATSGroupID("my-group"),
        nova.WithNATSTopicPrefix("myapp"),
        nova.WithNATSAutoCommit(false),
        nova.WithNATSAckWait(30*time.Second),
        nova.WithNATSDelaySlots(24, time.Hour), // 24 个延迟槽，每个 1 小时
    ),
)
if err != nil {
    panic(err)
}
defer queue.Stop()
```

### 3. 批量处理与聚合器

库提供了三种类型的聚合器用于批量处理。批量处理器实现 `nova.IBatchHandler`：

```go
type emailBatchHandler struct{}

func (emailBatchHandler) ProcessBatch(ctx context.Context, tasks []*nova.Task) error {
    // 批量处理任务
    fmt.Printf("正在处理 %d 个任务\n", len(tasks))
    return nil
}
```

#### 数量聚合器

当任务数量达到阈值时刷新：

```go
queue, err := nova.NewTaskQueue(
    nova.WithNATS(mqnats.Config{URL: "nats://127.0.0.1:4222"}),
    nova.WithGroupID("my-group"),
    nova.WithTopicPrefix("myapp"),
)
if err != nil {
    panic(err)
}
defer queue.Stop()

// 创建数量聚合器（当累积 100 个任务时刷新）
aggregator := nova.NewCountAggregator(100)

// 启动批量消费者
queue.StartBatch(emailBatchHandler{}, aggregator)

// 批量入队
tasks := []*nova.Task{
    {Type: "email", Payload: []byte("email1")},
    {Type: "email", Payload: []byte("email2")},
}
queue.EnqueueBatch(tasks, nova.PriorityOpt(nova.PriorityNormal))
```

#### 时间聚合器

当时间窗口到达时刷新：

```go
// 创建时间聚合器（每 10 秒刷新一次）
aggregator := nova.NewTimeAggregator(10 * time.Second)

queue.StartBatch(emailBatchHandler{}, aggregator)
```

#### 时间-数量聚合器

当时间窗口到达或任务数量达到阈值时刷新：

```go
// 创建时间-数量聚合器（当 100 个任务或 10 秒过去时刷新）
aggregator := nova.NewTimeCountAggregator(100, 10*time.Second)

queue.StartBatch(emailBatchHandler{}, aggregator)
```

### 4. 消息格式

库支持多种消息格式：

```go
conn := mqnats.Config{URL: "nats://127.0.0.1:4222"}

// JSON（默认）
queue, err := nova.NewTaskQueue(
    nova.WithNATS(conn),
    nova.WithMessageFormat(nova.MessageFormatJSON),
)

// Blob（原始字节）
queue, err := nova.NewTaskQueue(
    nova.WithNATS(conn),
    nova.WithMessageFormat(nova.MessageFormatBlob),
)

// Protobuf
queue, err := nova.NewTaskQueue(
    nova.WithNATS(conn),
    nova.WithMessageFormat(nova.MessageFormatProtobuf),
)

// Sonic（高性能 JSON）
queue, err := nova.NewTaskQueue(
    nova.WithNATS(conn),
    nova.WithMessageFormat(nova.MessageFormatSonic),
)
```

### 5. 任务记录（MySQL）

可选的基于 MySQL 的任务状态跟踪：

```go
import (
    "gorm.io/driver/mysql"
    "gorm.io/gorm"
)

dsn := "user:password@tcp(localhost:3306)/database?charset=utf8mb4&parseTime=True&loc=Local"
db, _ := gorm.Open(mysql.Open(dsn), &gorm.Config{})
recorder, _ := nova.NewTaskRecorder(db, "")

queue, err := nova.NewTaskQueue(
    nova.WithNATS(mqnats.Config{URL: "nats://127.0.0.1:4222"}),
    nova.WithTaskRecorder(recorder),
)
```

## 任务选项

在入队任务时，可以指定各种选项：

```go
// 优先级
queue.Enqueue(task, nova.PriorityOpt(nova.PriorityHigh))
queue.Enqueue(task, nova.PriorityOpt(nova.PriorityNormal))
queue.Enqueue(task, nova.PriorityOpt(nova.PriorityLow))

// 计划执行时间
queue.Enqueue(task, nova.ProcessAt(time.Now().Add(1*time.Hour)))
queue.Enqueue(task, nova.ProcessIn(30*time.Minute))

// 自定义队列名称
queue.Enqueue(task, nova.Queue("custom-queue"))

// 组合选项
queue.Enqueue(task,
    nova.PriorityOpt(nova.PriorityHigh),
    nova.ProcessIn(5*time.Minute),
    nova.Queue("important-tasks"),
)
```

## 配置选项

### 通用选项

- `WithGroupID(groupID string)`: 设置消费组
- `WithTopicPrefix(prefix string)`: 设置主题前缀
- `WithDelaySlots(count int, duration time.Duration)`: 配置延迟槽
- `WithMessageFormat(format MessageFormat)`: 设置消息格式
- `WithMessageCodec(codec MessageCodec)`: 设置自定义消息编解码器
- `WithTaskRecorder(recorder TaskRecorder)`: 设置任务记录器

### NATS 选项

传给 `nova.WithNATS(conn mqnats.Config, opts ...nova.NATSOption)`：

- `WithNATSClientProgramName(programName string)`: 设置客户端程序名（未指定消费组时也作为默认消费组）
- `WithNATSGroupID(groupID string)`: 设置消费组（durable 消费者名称）
- `WithNATSTopicPrefix(prefix string)`: 设置主题前缀
- `WithNATSAutoCommit(autoCommit bool)`: 读到消息即确认，而不是处理成功后确认（默认 `false`）
- `WithNATSAckWait(ackWait time.Duration)`: 设置重投前的确认超时（默认 30 秒），处理中的消息会定期续期
- `WithNATSDelaySlots(count int, duration time.Duration)`: 配置延迟槽

## API 参考

### TaskQueue 接口

```go
type TaskQueue interface {
    // 入队单个任务
    Enqueue(task *Task, opts ...Option) (*Result, error)

    // 入队多个任务
    EnqueueBatch(tasks []*Task, opts ...Option) (*Result, error)

    // 使用单任务处理器启动消费者
    Start(handler IHandler) error

    // 使用批量处理器和聚合器启动消费者
    StartBatch(handler IBatchHandler, agg IAggregator) error

    // 停止消费者
    Stop() error
}
```

### Task 结构

```go
type Task struct {
    Type    string // 任务类型标识符
    Payload []byte // 任务数据
}
```

### 优先级级别

- `PriorityHigh`: 高优先级（值：3）
- `PriorityNormal`: 普通优先级（值：2）
- `PriorityLow`: 低优先级（值：1）

## 最佳实践

1. **始终调用 `Stop()`**：确保在关闭时调用 `queue.Stop()` 以正确清理资源。

2. **错误处理**：始终检查 `NewTaskQueue`、`Start` 和 `Enqueue` 方法返回的错误。

3. **上下文使用**：在处理函数中使用 context 进行取消和超时控制。

4. **批量处理**：在高吞吐量场景中使用批量处理以减少开销。

5. **消息格式**：根据需求选择适当的消息格式：
   - JSON：人类可读，适合调试
   - Protobuf：紧凑，适合生产环境
   - Sonic：快速 JSON 解析，适合高性能场景
   - Blob：用于原始二进制数据

6. **延迟槽**：根据延迟需求配置延迟槽。更多槽提供更细的粒度，但会消耗更多资源。

## 许可证

[您的许可证]
