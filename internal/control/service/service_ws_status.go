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

package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/arcentrix/arcentra/internal/control/model"
	"github.com/arcentrix/arcentra/pkg/log"
	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
	"github.com/arcentrix/arcentra/pkg/safe"
	"github.com/arcentrix/arcentra/pkg/ws"
	"github.com/bytedance/sonic"
)

type statusSubscription struct {
	params WSParams
	// 以下取自订阅时的步骤记录，用于和事件按名称、运行精确匹配
	pipelineRunID string
	jobName       string
	stepName      string
	lastStatus    int
}

// statusPollInterval 为轮询订阅步骤状态的间隔；Agent 执行的步骤经 gRPC 回报状态，不产生步骤事件
var statusPollInterval = time.Second

var (
	statusTopic = "EVENT_PIPELINE"
	clientID    = "arcentra-ws-status"
)

func (h *WSHandle) handleStatus(conn ws.Conn, action string, params WSParams) error {
	switch action {
	case actionUnsubscribe:
		h.removeStatusSubscription(conn.ID())
		return h.sendMessage(conn, channelStatus, "unsubscribed", params, nil)
	case actionSubscribe:
	default:
		return h.sendError(conn, channelStatus, params, fmt.Sprintf("unknown action: %s", action))
	}

	stepRun, err := h.getStepRun(params)
	if err != nil {
		return h.sendError(conn, channelStatus, params, fmt.Sprintf("load status failed: %v", err))
	}
	if stepRun == nil {
		return h.sendError(conn, channelStatus, params, "step run not found")
	}

	_ = h.sendMessage(conn, channelStatus, "status_snapshot", params, stepRun)

	if !isRunningStatus(stepRun.Status) {
		return nil
	}

	h.addStatusSubscription(conn.ID(), params, stepRun)
	h.startStatusConsumer()
	return nil
}

func (h *WSHandle) addStatusSubscription(connID string, params WSParams, stepRun *model.StepRun) {
	sub := &statusSubscription{params: params, jobName: deriveJobName(params.PipelineID, params.JobID)}
	if stepRun != nil {
		sub.pipelineRunID = stepRun.PipelineRunID
		sub.stepName = stepRun.Name
		sub.lastStatus = stepRun.Status
	}
	h.statusMu.Lock()
	defer h.statusMu.Unlock()
	h.statusSubs[connID] = sub
}

func (h *WSHandle) removeStatusSubscription(connID string) {
	h.statusMu.Lock()
	defer h.statusMu.Unlock()
	delete(h.statusSubs, connID)
}

func (h *WSHandle) startStatusConsumer() {
	h.statusConsume.Do(func() {
		safe.Go(func() {
			h.consumeStatusEvents()
		})
		safe.Go(func() {
			h.pollStatusSubscriptions()
		})
	})
}

// pollStatusSubscriptions 定期读取订阅步骤的最新状态，有变化时推送，进入终态后结束订阅
func (h *WSHandle) pollStatusSubscriptions() {
	ticker := time.NewTicker(statusPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-h.statusStop:
			return
		case <-ticker.C:
			h.refreshStatusSubscriptions()
		}
	}
}

func (h *WSHandle) refreshStatusSubscriptions() {
	type pending struct {
		connID string
		params WSParams
		last   int
	}
	h.statusMu.RLock()
	subs := make([]pending, 0, len(h.statusSubs))
	for connID, sub := range h.statusSubs {
		subs = append(subs, pending{connID: connID, params: sub.params, last: sub.lastStatus})
	}
	h.statusMu.RUnlock()

	for _, item := range subs {
		stepRun, err := h.getStepRun(item.params)
		if err != nil || stepRun == nil || stepRun.Status == item.last {
			continue
		}
		h.statusMu.Lock()
		sub, ok := h.statusSubs[item.connID]
		if ok && sub.params == item.params {
			sub.lastStatus = stepRun.Status
			if !isRunningStatus(stepRun.Status) {
				delete(h.statusSubs, item.connID)
			}
		}
		h.statusMu.Unlock()
		if !ok || sub.params != item.params {
			continue
		}
		conn, found := h.hub.GetConn(item.connID)
		if !found {
			continue
		}
		_ = h.sendMessage(conn, channelStatus, "status", item.params, map[string]any{
			"pipelineId": item.params.PipelineID,
			"jobId":      item.params.JobID,
			"stepRunId":  item.params.StepRunID,
			"eventType":  "arcentra.step.status",
			"status":     stepStatusName(stepRun.Status),
			"subject":    "",
			"raw":        stepRun,
		})
	}
}

// stepStatusName 把步骤状态码转成事件里使用的状态名
func stepStatusName(status int) string {
	switch status {
	case model.JobRunStatusPending:
		return "pending"
	case model.JobRunStatusQueued:
		return "queued"
	case model.JobRunStatusRunning:
		return "running"
	case model.JobRunStatusSuccess:
		return "succeeded"
	case model.JobRunStatusFailed:
		return "failed"
	case model.JobRunStatusCancelled:
		return "cancelled"
	case model.JobRunStatusTimeout:
		return "timeout"
	case model.JobRunStatusSkipped:
		return "skipped"
	default:
		return "unknown"
	}
}

func (h *WSHandle) consumeStatusEvents() {
	if !h.natsCfg.Enabled() {
		return
	}

	// 不设消费组：每个控制面实例都收到全部状态事件，再推给自己持有的 WebSocket 连接
	consumer, err := mqnats.NewConsumer(h.natsCfg, clientID, mqnats.WithConsumerAutoOffsetReset(mqnats.OffsetLatest))
	if err != nil {
		log.Warnw("failed to create nats status consumer", "error", err)
		return
	}
	defer func() { _ = consumer.Close() }()

	if err := consumer.Subscribe([]string{statusTopic}); err != nil {
		log.Warnw("failed to subscribe status topic", "error", err)
		return
	}

	for {
		select {
		case <-h.statusStop:
			return
		default:
		}

		msg, err := consumer.ReadMessage(200 * time.Millisecond)
		if err != nil {
			continue
		}

		var event map[string]any
		if err := sonic.Unmarshal(msg.Value, &event); err != nil {
			continue
		}

		h.dispatchStatusEvent(event)
	}
}

func (h *WSHandle) dispatchStatusEvent(event map[string]any) {
	info := parseEventInfo(event)
	if info.pipelineID == "" {
		return
	}

	h.statusMu.RLock()
	defer h.statusMu.RUnlock()
	for connID, sub := range h.statusSubs {
		if !matchStatusSubscription(sub, info) {
			continue
		}
		conn, ok := h.hub.GetConn(connID)
		if !ok {
			continue
		}
		payload := map[string]any{
			"pipelineId": sub.params.PipelineID,
			"jobId":      sub.params.JobID,
			"stepRunId":  sub.params.StepRunID,
			"eventType":  info.eventType,
			"status":     info.status,
			"subject":    info.subject,
			"raw":        event,
		}
		_ = h.sendMessage(conn, channelStatus, "status", sub.params, payload)
	}
}

func (h *WSHandle) getStepRun(params WSParams) (*model.StepRun, error) {
	if h.stepRunRepo == nil {
		return nil, fmt.Errorf("step run repository is not available")
	}
	return h.stepRunRepo.Get(context.Background(), params.PipelineID, params.JobID, params.StepRunID)
}

func isRunningStatus(status int) bool {
	switch status {
	case 1, 2, 3:
		return true
	default:
		return false
	}
}

type eventInfo struct {
	eventType     string
	subject       string
	status        string
	pipelineID    string
	pipelineRunID string
	jobName       string
	stepName      string
	jobID         string
	stepRunID     string
}

func parseEventInfo(event map[string]any) eventInfo {
	info := eventInfo{}
	if value, ok := event["type"].(string); ok {
		info.eventType = value
	}
	if value, ok := event["subject"].(string); ok {
		info.subject = value
	}

	if value, ok := event["pipelineID"].(string); ok {
		info.pipelineID = value
	}
	if value, ok := event["pipelineRunID"].(string); ok {
		info.pipelineRunID = value
	}
	if value, ok := event["stepId"].(string); ok {
		info.stepName = value
	}

	if data, ok := event["data"].(map[string]any); ok {
		if status, ok := data["status"].(string); ok {
			info.status = status
		}
	}

	if info.subject != "" {
		// 主题里的是流水线命名空间，不是 ID，只取作业名和步骤名
		_, jobName, stepName := parseSubject(info.subject)
		if info.jobName == "" {
			info.jobName = jobName
		}
		if info.stepName == "" {
			info.stepName = stepName
		}
	}

	if info.pipelineID != "" && info.jobName != "" {
		info.jobID = info.pipelineID + "-" + info.jobName
	}
	if info.jobID != "" && info.stepName != "" {
		info.stepRunID = info.jobID + "-" + info.stepName
	}

	return info
}

func parseSubject(subject string) (pipelineID, jobName, stepName string) {
	if strings.HasPrefix(subject, "pipeline/") {
		parts := strings.Split(subject, "/")
		if len(parts) >= 2 {
			pipelineID = parts[1]
		}
		if len(parts) >= 4 && parts[2] == "step" {
			stepName = parts[3]
		}
		return
	}

	if !strings.HasPrefix(subject, "pipeline:") {
		return
	}

	parts := strings.Split(subject, ":")
	for i := 0; i < len(parts)-1; i++ {
		switch parts[i] {
		case "pipeline":
			pipelineID = parts[i+1]
		case "job":
			jobName = parts[i+1]
		case "step":
			stepName = parts[i+1]
		}
	}
	return
}

func matchStatusSubscription(sub *statusSubscription, info eventInfo) bool {
	if sub == nil {
		return false
	}
	params := sub.params
	// 事件必须带流水线 ID；只有命名空间的旧事件无法区分同名流水线
	if info.pipelineID == "" || params.PipelineID != info.pipelineID {
		return false
	}
	if sub.pipelineRunID != "" && info.pipelineRunID != "" && sub.pipelineRunID != info.pipelineRunID {
		return false
	}

	jobName := sub.jobName
	if jobName == "" {
		jobName = deriveJobName(params.PipelineID, params.JobID)
	}
	stepName := sub.stepName
	if stepName == "" {
		stepName = deriveStepName(params.JobID, params.StepRunID)
	}

	if info.jobName != "" && jobName != "" && info.jobName != jobName {
		return false
	}
	if info.stepName != "" && stepName != "" && info.stepName != stepName {
		return false
	}
	return true
}

func deriveJobName(pipelineID, jobID string) string {
	prefix := pipelineID + "-"
	if strings.HasPrefix(jobID, prefix) {
		return strings.TrimPrefix(jobID, prefix)
	}
	return jobID
}

func deriveStepName(jobID, stepRunID string) string {
	prefix := jobID + "-"
	if strings.HasPrefix(stepRunID, prefix) {
		return strings.TrimPrefix(stepRunID, prefix)
	}
	return stepRunID
}
