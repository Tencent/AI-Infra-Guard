// Copyright (c) 2024-2026 Tencent Zhuque Lab. All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// Requirement: Any integration or derivative work must explicitly attribute
// Tencent Zhuque Lab (https://github.com/Tencent/AI-Infra-Guard) in its
// documentation or user interface, as detailed in the NOTICE file.

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubTask struct {
	name string
	exec func(ctx context.Context, request TaskRequest, callbacks TaskCallbacks) error
}

func (s *stubTask) GetName() string {
	return s.name
}

func (s *stubTask) Execute(ctx context.Context, request TaskRequest, callbacks TaskCallbacks) error {
	if s.exec != nil {
		return s.exec(ctx, request, callbacks)
	}
	return nil
}

func marshalAgentMsg(t *testing.T, msgType string, payload interface{}) []byte {
	t.Helper()
	rawPayload, err := json.Marshal(payload)
	require.NoError(t, err)
	rawMsg, err := json.Marshal(ResponseData{
		Type:    msgType,
		Content: rawPayload,
	})
	require.NoError(t, err)
	return rawMsg
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal(msg)
}

func TestProcessMessageUnknownTaskTypeDoesNotLeakTask(t *testing.T) {
	a := NewAgent(AgentConfig{Info: AgentInfo{ID: "agent-unknown-task"}})
	defer a.Stop()

	msg := marshalAgentMsg(t, ServerMsgTypeTaskAssign, TaskRequest{
		SessionId: "sess-unknown",
		TaskType:  "Unregistered-Task-Type",
	})
	require.NoError(t, a.processMessage(msg))

	assert.Nil(t, a.GetTaskBySessionId("sess-unknown"))
	a.mutex.RLock()
	taskCount := len(a.Tasks)
	a.mutex.RUnlock()
	assert.Equal(t, 0, taskCount)
}

func TestProcessMessageCancelsTaskContextOnFinish(t *testing.T) {
	tests := []struct {
		name      string
		execErr   error
		expectErr bool
	}{
		{name: "completed task"},
		{name: "failed task", execErr: errors.New("boom"), expectErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := NewAgent(AgentConfig{Info: AgentInfo{ID: "agent-ctx-cleanup"}})
			defer a.Stop()

			ctxCh := make(chan context.Context, 1)
			a.RegisterTaskFunc(&stubTask{
				name: "Stub-Task",
				exec: func(ctx context.Context, request TaskRequest, callbacks TaskCallbacks) error {
					ctxCh <- ctx
					return tt.execErr
				},
			})

			sessionID := "sess-" + tt.name
			msg := marshalAgentMsg(t, ServerMsgTypeTaskAssign, TaskRequest{
				SessionId: sessionID,
				TaskType:  "Stub-Task",
			})
			require.NoError(t, a.processMessage(msg))

			var capturedCtx context.Context
			select {
			case capturedCtx = <-ctxCh:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for task execution")
			}

			waitUntil(t, 2*time.Second, func() bool {
				return a.GetTaskBySessionId(sessionID) == nil
			}, "timed out waiting for task removal")

			assert.ErrorIs(t, capturedCtx.Err(), context.Canceled,
				"task context must be canceled once execution finishes to avoid leaking children on a.ctx")

			if tt.expectErr {
				select {
				case raw := <-a.sendChan:
					errMsg, ok := raw.(ErrorUpdateContent)
					require.True(t, ok, "expected ErrorUpdateContent on sendChan")
					assert.Equal(t, "boom", errMsg.Content.Event.Message)
				case <-time.After(time.Second):
					t.Fatal("expected error event on sendChan")
				}
			}
		})
	}
}

func TestProcessMessageTerminateCancelsRunningTask(t *testing.T) {
	a := NewAgent(AgentConfig{Info: AgentInfo{ID: "agent-terminate"}})
	defer a.Stop()

	started := make(chan struct{})
	execErrCh := make(chan error, 1)
	a.RegisterTaskFunc(&stubTask{
		name: "Blocking-Task",
		exec: func(ctx context.Context, request TaskRequest, callbacks TaskCallbacks) error {
			close(started)
			<-ctx.Done()
			execErrCh <- ctx.Err()
			return ctx.Err()
		},
	})

	assignMsg := marshalAgentMsg(t, ServerMsgTypeTaskAssign, TaskRequest{
		SessionId: "sess-cancel",
		TaskType:  "Blocking-Task",
	})
	require.NoError(t, a.processMessage(assignMsg))

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for task start")
	}
	require.NotNil(t, a.GetTaskBySessionId("sess-cancel"))

	termMsg := marshalAgentMsg(t, ServerMsgTypeTerminate, TerminateTaskRequest{
		SessionID: "sess-cancel",
		Reason:    "user canceled",
	})
	require.NoError(t, a.processMessage(termMsg))

	select {
	case err := <-execErrCh:
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for task cancellation")
	}

	waitUntil(t, 2*time.Second, func() bool {
		return a.GetTaskBySessionId("sess-cancel") == nil
	}, "timed out waiting for canceled task removal")

	select {
	case unexpected := <-a.sendChan:
		t.Fatalf("expected no error event for canceled task, got %#v", unexpected)
	default:
	}
}

func TestProcessMessageConcurrentAssignAndRemove(t *testing.T) {
	a := NewAgent(AgentConfig{Info: AgentInfo{ID: "agent-concurrent"}})
	defer a.Stop()

	const totalTasks = 40
	var executed int32
	a.RegisterTaskFunc(&stubTask{
		name: "Fast-Task",
		exec: func(ctx context.Context, request TaskRequest, callbacks TaskCallbacks) error {
			atomic.AddInt32(&executed, 1)
			return nil
		},
	})

	var readerWG sync.WaitGroup
	stopReaders := make(chan struct{})
	readerWG.Add(1)
	go func() {
		defer readerWG.Done()
		for i := 0; ; i++ {
			select {
			case <-stopReaders:
				return
			default:
				_ = a.GetTaskBySessionId(fmt.Sprintf("sess-%d", i%totalTasks))
				if i < 5 {
					a.RegisterTaskFunc(&stubTask{name: fmt.Sprintf("Extra-Task-%d", i)})
				}
			}
		}
	}()

	for i := 0; i < totalTasks; i++ {
		msg := marshalAgentMsg(t, ServerMsgTypeTaskAssign, TaskRequest{
			SessionId: fmt.Sprintf("sess-%d", i),
			TaskType:  "Fast-Task",
		})
		require.NoError(t, a.processMessage(msg))
	}

	waitUntil(t, 5*time.Second, func() bool {
		if atomic.LoadInt32(&executed) < totalTasks {
			return false
		}
		a.mutex.RLock()
		remaining := len(a.Tasks)
		a.mutex.RUnlock()
		return remaining == 0
	}, "timed out waiting for all concurrent tasks to complete and clean up")

	close(stopReaders)
	readerWG.Wait()
	assert.Equal(t, int32(totalTasks), atomic.LoadInt32(&executed))
}
