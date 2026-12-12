package taskqueue

import (
	"strings"
	"testing"
)

func TestAgentRoutingIsolation(t *testing.T) {
	for _, agent := range []string{"agent-1", "agent/with unsafe characters", ""} {
		work, control := AgentQueue(agent), AgentControlQueue(agent)
		if work == control || !strings.HasPrefix(work, AgentTopicPrefix(agent)) {
			t.Fatal("work and control queues must be isolated")
		}
		// NATS subject 中空白、通配符和点号都有特殊含义
		if strings.ContainsAny(work, " /:.*>") || strings.ContainsAny(control, " /:.*>") {
			t.Fatal("unsafe NATS subject token")
		}
		if work != AgentQueue(agent) {
			t.Fatal("routing must be deterministic")
		}
	}
	if AgentQueue("one") == AgentQueue("two") {
		t.Fatal("agents must not consume each other's jobs")
	}
}
