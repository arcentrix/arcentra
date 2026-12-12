# Nova Task Queue

Nova is a task queue library for Go built on NATS JetStream.

## Features

- **NATS JetStream Broker**: Persistent messages, explicit acknowledgement, redelivery and competing consumers
- **Delayed Tasks**: Built-in support for scheduled and delayed task execution
- **Priority Queues**: Support for high, normal, and low priority task queues
- **Batch Processing**: Efficient batch processing with configurable aggregators
- **Message Formats**: Support for JSON, Blob, Protobuf, and Sonic message formats
- **Task Recording**: Optional MySQL-based task status tracking
- **Flexible Configuration**: Option pattern for clean and extensible configuration
- **Thread-Safe**: Fully concurrent-safe implementation

## Broker

`QueueProviderNATS` (`"nats"`) is the only provider. The connection is described by
`mqnats.Config` from `pkg/mq/nats` and supports user/password, token, NKey seed file,
credentials file and TLS.

JetStream (not core NATS) is used because tasks must survive restarts:

- All topics live in one stream (default `ARCENTRA`, subjects `arcentra.>`, file storage,
  168h retention). The stream is created on first use if it does not exist.
- A topic maps to the subject `<subjectPrefix>.<topic>`; characters that are invalid in
  subjects are replaced with `_`.
- A consumer group maps to a durable pull consumer: instances with the same group share
  (compete for) messages.
- Messages are acknowledged explicitly after the handler succeeds. Unacknowledged messages
  are redelivered after the ack wait (default 30s); messages still being processed are kept
  alive with periodic in-progress acknowledgements, so long tasks are not redelivered while
  running.
- Handler errors are retried; messages that cannot be decoded are moved to
  `<prefix>_DEAD_LETTER` and then acknowledged.

## Installation

```bash
go get github.com/arcentrix/arcentra/pkg/nova
```

## Quick Start

### Basic Usage with NATS

```go
package main

import (
    "context"
    "fmt"

    mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
    "github.com/arcentrix/arcentra/pkg/nova"
)

func main() {
    // Create a task queue with NATS JetStream (start the server with `nats-server -js`)
    queue, err := nova.NewTaskQueue(
        nova.WithNATS(mqnats.Config{URL: "nats://127.0.0.1:4222"}),
        nova.WithGroupID("my-group"),
        nova.WithTopicPrefix("myapp"),
    )
    if err != nil {
        panic(err)
    }
    defer queue.Stop()

    // Enqueue a task
    result, err := queue.Enqueue(&nova.Task{
        Type:    "email",
        Payload: []byte("send email"),
    }, nova.PriorityOpt(nova.PriorityHigh))
    if err != nil {
        panic(err)
    }
    fmt.Printf("Task enqueued: %s\n", result.ID)

    // Start consumer
    err = queue.Start(nova.HandlerFunc(func(ctx context.Context, task *nova.Task) error {
        // Process task
        fmt.Printf("Processing task: %s\n", task.Type)
        return nil
    }))
    if err != nil {
        panic(err)
    }

    // Keep running
    select {}
}
```

## Detailed Usage

### 1. Using NATS (Basic Configuration)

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

// Enqueue a delayed task
queue.Enqueue(&nova.Task{
    Type:    "email",
    Payload: []byte("send email"),
},
    nova.PriorityOpt(nova.PriorityHigh),
    nova.ProcessIn(5*time.Minute), // Execute after 5 minutes
)

// Start consumer
queue.Start(nova.HandlerFunc(func(ctx context.Context, task *nova.Task) error {
    // Process task
    return nil
}))
```

### 2. Using NATS (Full Configuration)

```go
conn := mqnats.Config{
    URL:            "nats://nats-1:4222,nats://nats-2:4222", // comma separated
    ConnectTimeout: 5,                                       // seconds
    // Authentication (use one of them)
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
        MaxBytesMB:    0, // unlimited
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
        nova.WithNATSDelaySlots(24, time.Hour), // 24 delay slots, 1 hour each
    ),
)
if err != nil {
    panic(err)
}
defer queue.Stop()
```

### 3. Batch Processing with Aggregators

The library provides three types of aggregators for batch processing. A batch handler
implements `nova.IBatchHandler`:

```go
type emailBatchHandler struct{}

func (emailBatchHandler) ProcessBatch(ctx context.Context, tasks []*nova.Task) error {
    // Process tasks in batch
    fmt.Printf("Processing %d tasks\n", len(tasks))
    return nil
}
```

#### Count Aggregator

Flushes when the task count reaches the threshold:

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

// Create count aggregator (flushes when 100 tasks accumulated)
aggregator := nova.NewCountAggregator(100)

// Start batch consumer
queue.StartBatch(emailBatchHandler{}, aggregator)

// Enqueue batch
tasks := []*nova.Task{
    {Type: "email", Payload: []byte("email1")},
    {Type: "email", Payload: []byte("email2")},
}
queue.EnqueueBatch(tasks, nova.PriorityOpt(nova.PriorityNormal))
```

#### Time Aggregator

Flushes when the time window is reached:

```go
// Create time aggregator (flushes every 10 seconds)
aggregator := nova.NewTimeAggregator(10 * time.Second)

queue.StartBatch(emailBatchHandler{}, aggregator)
```

#### Time-Count Aggregator

Flushes when either the time window is reached or the task count threshold is reached:

```go
// Create time-count aggregator (flushes when 100 tasks OR 10 seconds elapsed)
aggregator := nova.NewTimeCountAggregator(100, 10*time.Second)

queue.StartBatch(emailBatchHandler{}, aggregator)
```

### 4. Message Formats

The library supports multiple message formats:

```go
conn := mqnats.Config{URL: "nats://127.0.0.1:4222"}

// JSON (default)
queue, err := nova.NewTaskQueue(
    nova.WithNATS(conn),
    nova.WithMessageFormat(nova.MessageFormatJSON),
)

// Blob (raw bytes)
queue, err := nova.NewTaskQueue(
    nova.WithNATS(conn),
    nova.WithMessageFormat(nova.MessageFormatBlob),
)

// Protobuf
queue, err := nova.NewTaskQueue(
    nova.WithNATS(conn),
    nova.WithMessageFormat(nova.MessageFormatProtobuf),
)

// Sonic (high-performance JSON)
queue, err := nova.NewTaskQueue(
    nova.WithNATS(conn),
    nova.WithMessageFormat(nova.MessageFormatSonic),
)
```

### 5. Task Recording (MySQL)

Optional task status tracking with MySQL:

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

## Task Options

When enqueueing tasks, you can specify various options:

```go
// Priority
queue.Enqueue(task, nova.PriorityOpt(nova.PriorityHigh))
queue.Enqueue(task, nova.PriorityOpt(nova.PriorityNormal))
queue.Enqueue(task, nova.PriorityOpt(nova.PriorityLow))

// Scheduled execution time
queue.Enqueue(task, nova.ProcessAt(time.Now().Add(1*time.Hour)))
queue.Enqueue(task, nova.ProcessIn(30*time.Minute))

// Custom queue name
queue.Enqueue(task, nova.Queue("custom-queue"))

// Combine options
queue.Enqueue(task,
    nova.PriorityOpt(nova.PriorityHigh),
    nova.ProcessIn(5*time.Minute),
    nova.Queue("important-tasks"),
)
```

## Configuration Options

### Common Options

- `WithGroupID(groupID string)`: Set consumer group
- `WithTopicPrefix(prefix string)`: Set topic prefix
- `WithDelaySlots(count int, duration time.Duration)`: Configure delay slots
- `WithMessageFormat(format MessageFormat)`: Set message format
- `WithMessageCodec(codec MessageCodec)`: Set custom message codec
- `WithTaskRecorder(recorder TaskRecorder)`: Set task recorder

### NATS Options

Passed to `nova.WithNATS(conn mqnats.Config, opts ...nova.NATSOption)`:

- `WithNATSClientProgramName(programName string)`: Set the client program name (also the default consumer group)
- `WithNATSGroupID(groupID string)`: Set the consumer group (durable consumer name)
- `WithNATSTopicPrefix(prefix string)`: Set the topic prefix
- `WithNATSAutoCommit(autoCommit bool)`: Acknowledge on read instead of after successful processing (default `false`)
- `WithNATSAckWait(ackWait time.Duration)`: Set the ack wait before redelivery (default 30s); in-flight messages are kept alive
- `WithNATSDelaySlots(count int, duration time.Duration)`: Configure delay slots

## API Reference

### TaskQueue Interface

```go
type TaskQueue interface {
    // Enqueue a single task
    Enqueue(task *Task, opts ...Option) (*Result, error)

    // Enqueue multiple tasks
    EnqueueBatch(tasks []*Task, opts ...Option) (*Result, error)

    // Start consumer with single task handler
    Start(handler IHandler) error

    // Start consumer with batch handler and aggregator
    StartBatch(handler IBatchHandler, agg IAggregator) error

    // Stop the consumer
    Stop() error
}
```

### Task Structure

```go
type Task struct {
    Type    string // Task type identifier
    Payload []byte // Task data
}
```

### Priority Levels

- `PriorityHigh`: High priority (value: 3)
- `PriorityNormal`: Normal priority (value: 2)
- `PriorityLow`: Low priority (value: 1)

## Best Practices

1. **Always call `Stop()`**: Make sure to call `queue.Stop()` when shutting down to properly clean up resources.

2. **Error Handling**: Always check errors returned from `NewTaskQueue`, `Start`, and `Enqueue` methods.

3. **Context Usage**: Use context for cancellation and timeout in your handlers.

4. **Batch Processing**: Use batch processing for high-throughput scenarios to reduce overhead.

5. **Message Format**: Choose the appropriate message format based on your needs:
   - JSON: Human-readable, good for debugging
   - Protobuf: Compact, efficient for production
   - Sonic: Fast JSON parsing for high-performance scenarios
   - Blob: For raw binary data

6. **Delay Slots**: Configure delay slots based on your delay requirements. More slots provide finer granularity but consume more resources.

## License

[Your License Here]
