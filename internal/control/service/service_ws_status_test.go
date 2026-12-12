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
	"sync"
	"testing"

	"github.com/arcentrix/arcentra/internal/control/model"
	"github.com/arcentrix/arcentra/internal/control/repo"
	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
	"github.com/arcentrix/arcentra/pkg/ws"
)

type statusTestConn struct {
	ws.Conn
	id  string
	mu  sync.Mutex
	out []WSResponse
}

func (c *statusTestConn) ID() string { return c.id }

func (c *statusTestConn) WriteJSON(v any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.out = append(c.out, v.(WSResponse))
	return nil
}

func (c *statusTestConn) messages() []WSResponse {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]WSResponse(nil), c.out...)
}

type statusTestHub struct {
	ws.Hub
	conns map[string]ws.Conn
}

func (h *statusTestHub) GetConn(id string) (ws.Conn, bool) {
	conn, ok := h.conns[id]
	return conn, ok
}

type statusTestStepRuns struct {
	repo.IStepRunRepository
	mu      sync.Mutex
	stepRun model.StepRun
}

func (r *statusTestStepRuns) Get(_ context.Context, pipelineID, jobID, stepRunID string) (*model.StepRun, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	value := r.stepRun
	return &value, nil
}

func (r *statusTestStepRuns) setStatus(status int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stepRun.Status = status
}

func newStatusTestHandle(t *testing.T) (*WSHandle, *statusTestConn, *statusTestStepRuns, WSParams) {
	t.Helper()
	params := WSParams{PipelineID: "01PIPELINE", JobID: "01PIPELINE-build", StepRunID: "01STEPRUNULID"}
	stepRuns := &statusTestStepRuns{stepRun: model.StepRun{
		StepRunID:     params.StepRunID,
		PipelineID:    params.PipelineID,
		PipelineRunID: "run-1",
		JobID:         params.JobID,
		Name:          "compile",
		Status:        model.JobRunStatusRunning,
	}}
	conn := &statusTestConn{id: "conn-1"}
	hub := &statusTestHub{conns: map[string]ws.Conn{conn.id: conn}}
	h := NewWSHandle(hub, nil, stepRuns, mqnats.Config{})
	return h, conn, stepRuns, params
}

func TestStatusSubscriptionMatchesStepEventsByNameAndRun(t *testing.T) {
	h, _, stepRuns, params := newStatusTestHandle(t)
	h.addStatusSubscription("conn-1", params, &stepRuns.stepRun)
	sub := h.statusSubs["conn-1"]

	stepEvent := map[string]any{
		"type":          "arcentra.step.succeeded",
		"subject":       "pipeline:demo:job:build:step:compile",
		"pipelineID":    params.PipelineID,
		"pipelineRunID": "run-1",
		"stepId":        "compile",
		"data":          map[string]any{"status": "succeeded"},
	}
	if !matchStatusSubscription(sub, parseEventInfo(stepEvent)) {
		t.Fatal("step event of the subscribed step must match")
	}

	otherStep := map[string]any{"pipelineID": params.PipelineID, "pipelineRunID": "run-1", "subject": "pipeline:demo:job:build:step:lint", "stepId": "lint"}
	if matchStatusSubscription(sub, parseEventInfo(otherStep)) {
		t.Fatal("another step of the same job must not match")
	}

	otherRun := map[string]any{"pipelineID": params.PipelineID, "pipelineRunID": "run-2", "subject": "pipeline:demo:job:build:step:compile", "stepId": "compile"}
	if matchStatusSubscription(sub, parseEventInfo(otherRun)) {
		t.Fatal("the same step in another run must not match")
	}

	namespaceOnly := map[string]any{"pipelineNamespace": "demo", "subject": "pipeline:demo:job:build:step:compile", "stepId": "compile"}
	if matchStatusSubscription(sub, parseEventInfo(namespaceOnly)) {
		t.Fatal("events without a pipeline ID cannot be attributed to the subscription")
	}
}

func TestStatusEventPayloadUsesSubscriptionIdentifiers(t *testing.T) {
	h, conn, stepRuns, params := newStatusTestHandle(t)
	h.addStatusSubscription("conn-1", params, &stepRuns.stepRun)

	h.dispatchStatusEvent(map[string]any{
		"type":          "arcentra.step.started",
		"subject":       "pipeline:demo:job:build:step:compile",
		"pipelineID":    params.PipelineID,
		"pipelineRunID": "run-1",
		"stepId":        "compile",
		"data":          map[string]any{"status": "running"},
	})

	got := conn.messages()
	if len(got) != 1 {
		t.Fatalf("expected one status push, got %d", len(got))
	}
	data := got[0].Data.(map[string]any)
	if data["stepRunId"] != params.StepRunID || data["jobId"] != params.JobID || data["status"] != "running" {
		t.Fatalf("unexpected payload: %#v", data)
	}
}

func TestStatusPollingPushesChangesUntilTerminal(t *testing.T) {
	h, conn, stepRuns, params := newStatusTestHandle(t)
	h.addStatusSubscription("conn-1", params, &stepRuns.stepRun)

	h.refreshStatusSubscriptions()
	if n := len(conn.messages()); n != 0 {
		t.Fatalf("unchanged status must not be pushed, got %d messages", n)
	}

	stepRuns.setStatus(model.JobRunStatusSuccess)
	h.refreshStatusSubscriptions()
	got := conn.messages()
	if len(got) != 1 || got[0].Type != "status" || got[0].Channel != channelStatus {
		t.Fatalf("expected one status push, got %#v", got)
	}
	if data := got[0].Data.(map[string]any); data["status"] != "succeeded" || data["stepRunId"] != params.StepRunID {
		t.Fatalf("unexpected payload: %#v", data)
	}
	if _, ok := h.statusSubs["conn-1"]; ok {
		t.Fatal("subscription must end once the step reaches a terminal status")
	}

	h.refreshStatusSubscriptions()
	if n := len(conn.messages()); n != 1 {
		t.Fatalf("no further pushes after terminal status, got %d", n)
	}
}
