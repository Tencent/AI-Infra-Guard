package websocket

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Tencent/AI-Infra-Guard/common/agent"
	"github.com/Tencent/AI-Infra-Guard/pkg/database"
	"github.com/stretchr/testify/require"
)

func resultEvent(target, fp string, cves ...string) map[string]interface{} {
	vulns := make([]interface{}, 0, len(cves))
	for _, c := range cves {
		vulns = append(vulns, map[string]interface{}{"cve": c})
	}
	return map[string]interface{}{
		"result": map[string]interface{}{
			"results": []interface{}{
				map[string]interface{}{"target_url": target, "fingerprint": fp, "vulnerabilities": vulns},
			},
		},
	}
}

func TestClassifyReverify(t *testing.T) {
	target, cve, component := "http://t", "CVE-1", "Ollama"

	state, rep, _ := classifyReverify(resultEvent(target, "Ollama:web:0.1.18", cve), target, cve, component, false)
	require.Equal(t, "reproduced", state)
	require.True(t, rep)

	// Same component still identified with a version, CVE gone -> fixed.
	state, rep, _ = classifyReverify(resultEvent(target, "Ollama:web:0.1.20"), target, cve, component, false)
	require.Equal(t, "fixed", state)
	require.False(t, rep)

	// Versionless fingerprint cannot prove a fix.
	state, _, _ = classifyReverify(resultEvent(target, "Ollama"), target, cve, component, false)
	require.Equal(t, "error", state)

	// A different component now answers the URL (proxy/login page, edited
	// fingerprint rule): absence of the CVE proves nothing.
	state, _, _ = classifyReverify(resultEvent(target, "nginx:web:1.20"), target, cve, component, false)
	require.Equal(t, "error", state)

	// A version belonging to another component in the concatenated fingerprint
	// is not version evidence for this component.
	state, _, _ = classifyReverify(resultEvent(target, "OllamaFastAPI:python:0.100"), target, cve, component, false)
	require.Equal(t, "error", state)

	state, _, _ = classifyReverify(resultEvent(target, ""), target, cve, component, false)
	require.Equal(t, "error", state) // reachable but not fingerprinted

	state, _, _ = classifyReverify(resultEvent(target, "Ollama:web", cve), target, cve, component, false)
	require.Equal(t, "error", state) // CVE claimed but the fingerprint has no version evidence

	// AI source: absent CVE in a deterministic re-run cannot be called "fixed".
	state, _, _ = classifyReverify(resultEvent(target, "Ollama:web:0.1.20"), target, cve, component, true)
	require.Equal(t, "error", state)

	state, _, _ = classifyReverify(map[string]interface{}{"result": map[string]interface{}{"results": []interface{}{}}}, target, cve, component, false)
	require.Equal(t, "error", state) // no entry for the target

	state, _, _ = classifyReverify("garbage", target, cve, component, false)
	require.Equal(t, "error", state)

	// Version evidence must come from the entry that reported the CVE even when
	// another entry for the same target is versionless.
	mixed := map[string]interface{}{"result": map[string]interface{}{"results": []interface{}{
		map[string]interface{}{
			"target_url":  target,
			"fingerprint": "Ollama:web:0.1.18",
			"vulnerabilities": []interface{}{
				map[string]interface{}{"cve": cve},
			},
		},
		map[string]interface{}{"target_url": target, "fingerprint": "Ollama"},
	}}}
	state, rep, _ = classifyReverify(mixed, target, cve, component, false)
	require.Equal(t, "reproduced", state)
	require.True(t, rep)
}

func TestCopyAttachmentsShadow(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	dir := t.TempDir()
	tm.fileConfig = &FileUploadConfig{UploadDir: dir}

	srcName := "report_123.pdf"
	require.NoError(t, os.WriteFile(dir+"/"+srcName, []byte("data"), 0644))

	names, copied, err := tm.copyAttachmentsShadow([]string{srcName})
	require.NoError(t, err)
	require.Len(t, names, 1)
	require.NotEqual(t, srcName, names[0])
	require.FileExists(t, copied[0])

	// Deleting the source file must not affect the shadow copy.
	require.NoError(t, os.Remove(dir+"/"+srcName))
	require.FileExists(t, copied[0])

	_, _, err = tm.copyAttachmentsShadow([]string{"nope.pdf"})
	require.Error(t, err)
}

func TestFindingAt(t *testing.T) {
	raw, err := json.Marshal(resultEvent("http://a", "fp", "CVE-A", "CVE-B"))
	require.NoError(t, err)

	tgt, cve, component, err := findingAt(raw, 1)
	require.NoError(t, err)
	require.Equal(t, "http://a", tgt)
	require.Equal(t, "CVE-B", cve)
	require.Equal(t, "fp", component) // derived from the fingerprint's name segment

	_, _, _, err = findingAt(raw, 5)
	require.Error(t, err)
}

func newDerivedReverify(t *testing.T, tm *TaskManager, id, parent string) {
	t.Helper()
	s := &database.Session{
		ID: id, Username: "alice", TaskType: agent.TaskTypeAIInfraScan,
		Status: TaskStatusDoing, RescanKind: "reverify", ParentSessionID: parent,
		Params: []byte(`{"reverify_source":"` + parent + `","reverify_target":"http://t","reverify_cve":"CVE-1","reverify_used_ai":false}`),
	}
	require.NoError(t, tm.taskStore.CreateSession(s))
}

func TestMaybeFinishReverifyWritesResult(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()

	src := &database.Session{ID: "src1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan, Content: "x", Status: TaskStatusDone, RescanKind: "normal"}
	require.NoError(t, tm.taskStore.CreateSession(src))

	newDerivedReverify(t, tm, "der1", "src1")
	tm.maybeFinishReverify("der1", "resultUpdate", resultEvent("http://t", "nginx/1.0", "CVE-1"))
	msg, err := tm.taskStore.GetLatestSessionEventByType("src1", "reverifyResult")
	require.NoError(t, err)
	var ev ReverifyResultEvent
	require.NoError(t, json.Unmarshal(msg.EventData, &ev))
	require.Equal(t, "reproduced", ev.Result.State)
	require.True(t, ev.Result.Reproduced)

	// The derived task is cleaned up after writing the conclusion.
	_, err = tm.taskStore.GetSession("der1")
	require.Error(t, err)

	newDerivedReverify(t, tm, "der2", "src1")
	tm.maybeFinishReverify("der2", "error", nil)
	msg, err = tm.taskStore.GetLatestSessionEventByType("src1", "reverifyResult")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(msg.EventData, &ev))
	require.Equal(t, "error", ev.Result.State)
}

func TestNormalTaskCannotForgeReverify(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()

	src := &database.Session{ID: "src1", Username: "alice", Status: TaskStatusDone, RescanKind: "normal"}
	require.NoError(t, tm.taskStore.CreateSession(src))

	// A normal task whose (client-controlled) params claim to be a re-verify must
	// not write into src1 nor delete itself.
	normal := &database.Session{
		ID: "n1", Username: "alice", Status: TaskStatusDoing, RescanKind: "normal",
		Params: []byte(`{"reverify_source":"src1","reverify_target":"http://t","reverify_cve":"CVE-1"}`),
	}
	require.NoError(t, tm.taskStore.CreateSession(normal))

	require.False(t, tm.maybeFinishReverify("n1", "resultUpdate", resultEvent("http://t", "nginx/1.0", "CVE-1")))

	_, err := tm.taskStore.GetLatestSessionEventByType("src1", "reverifyResult")
	require.Error(t, err) // nothing written to the (forged) source
	if _, err := tm.taskStore.GetSession("n1"); err != nil {
		t.Fatalf("normal task must not be deleted: %v", err)
	}
}

func TestRescanTaskValidation(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()

	_, err := tm.RescanTask("nope", "alice", "t", nil, "")
	require.Error(t, err)

	src := &database.Session{ID: "s1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan, Content: "x", Status: TaskStatusDone, RescanKind: "normal"}
	require.NoError(t, tm.taskStore.CreateSession(src))

	_, err = tm.RescanTask("s1", "bob", "t", nil, "")
	require.Error(t, err) // not owner

	require.NoError(t, tm.taskStore.UpdateSessionStatus("s1", TaskStatusDoing))
	_, err = tm.RescanTask("s1", "alice", "t", nil, "")
	require.Error(t, err) // still running
}

func TestReverifyFindingValidation(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()

	src := &database.Session{ID: "s1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan, Content: "x", Status: TaskStatusDone, RescanKind: "normal"}
	require.NoError(t, tm.taskStore.CreateSession(src))

	_, err := tm.ReverifyFinding("s1", "bob", "t", 0, "")
	require.Error(t, err) // not owner

	_, err = tm.ReverifyFinding("s1", "alice", "t", 0, "")
	require.Error(t, err) // no result stored yet

	require.NoError(t, tm.taskStore.StoreEvent("m1", "s1", "resultUpdate", resultEvent("http://t", "fp", "CVE-1"), 1))
	_, err = tm.ReverifyFinding("s1", "alice", "t", 5, "")
	require.Error(t, err) // index out of range

	src2 := &database.Session{ID: "s2", Username: "alice", TaskType: agent.TaskTypeMcpScan, Status: TaskStatusDone, RescanKind: "normal"}
	require.NoError(t, tm.taskStore.CreateSession(src2))
	_, err = tm.ReverifyFinding("s2", "alice", "t", 0, "")
	require.Error(t, err) // not an Infra task
}

func TestConcludeReverifyExactlyOnce(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()

	src := &database.Session{ID: "src1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan, Content: "x", Status: TaskStatusDone, RescanKind: "normal"}
	require.NoError(t, tm.taskStore.CreateSession(src))
	newDerivedReverify(t, tm, "der1", "src1")

	require.True(t, tm.maybeFinishReverify("der1", "resultUpdate", resultEvent("http://t", "Ollama:web:0.1.18", "CVE-1")))
	// Every other terminal path loses the claim and must not write again.
	require.False(t, tm.maybeFinishReverify("der1", "error", nil))
	require.False(t, tm.concludeReverify("der1", "error", "late", false))

	msgs, err := tm.taskStore.GetSessionEventsByType("src1", "reverifyResult")
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	var ev ReverifyResultEvent
	require.NoError(t, json.Unmarshal(msgs[0].EventData, &ev))
	require.Equal(t, "reproduced", ev.Result.State)
}

func TestReverifyAgentDisconnectRaceConcludesOnce(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()

	src := &database.Session{ID: "src1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan, Content: "x", Status: TaskStatusDone, RescanKind: "normal"}
	require.NoError(t, tm.taskStore.CreateSession(src))
	child := &database.Session{
		ID: "der1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan,
		Status: TaskStatusDoing, RescanKind: "reverify", ParentSessionID: "src1", AssignedAgent: "a1",
		Params: []byte(`{"reverify_target":"http://t","reverify_cve":"CVE-1"}`),
	}
	require.NoError(t, tm.taskStore.CreateSession(child))

	// The agent disconnect concludes error first; the late result event must not
	// overwrite it with a second conclusion.
	tm.FailReverifiesForAgent("a1")
	require.False(t, tm.maybeFinishReverify("der1", "resultUpdate", resultEvent("http://t", "Ollama:web:0.1.18", "CVE-1")))

	msgs, err := tm.taskStore.GetSessionEventsByType("src1", "reverifyResult")
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	var ev ReverifyResultEvent
	require.NoError(t, json.Unmarshal(msgs[0].EventData, &ev))
	require.Equal(t, "error", ev.Result.State)
}

func TestRescanRejectsActiveDerivedTask(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()

	src := &database.Session{ID: "s1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan, Content: "x", Status: TaskStatusDone, RescanKind: "normal"}
	require.NoError(t, tm.taskStore.CreateSession(src))
	child := &database.Session{
		ID: "c1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan, Content: "x",
		Status: TaskStatusDoing, RescanKind: "normal", ParentSessionID: "s1",
	}
	require.NoError(t, tm.taskStore.CreateSession(child))

	_, err := tm.RescanTask("s1", "alice", "t", nil, "")
	require.ErrorContains(t, err, "正在执行的重扫任务")

	// Once the derived task is terminal a new rescan may start.
	require.NoError(t, tm.taskStore.UpdateSessionStatus("c1", TaskStatusDone))
	_, err = tm.RescanTask("s1", "alice", "t", nil, "")
	require.Error(t, err) // fails at dispatch (no agent), not at the guard
	require.NotContains(t, err.Error(), "正在执行的重扫任务")
}

func TestRescanRejectsReverifyChild(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()

	child := &database.Session{
		ID: "der1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan, Content: "x",
		Status: TaskStatusDone, RescanKind: "reverify", ParentSessionID: "src1",
	}
	require.NoError(t, tm.taskStore.CreateSession(child))

	_, err := tm.RescanTask("der1", "alice", "t", nil, "")
	require.ErrorContains(t, err, "派生复验任务不支持重扫")
}

func writeCVETestRule(t *testing.T, dir, cve string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "comp"), 0755))
	body := "info:\n  name: comp\n  cve: " + cve + "\nrule: version <= \"1.0\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "comp", cve+".yaml"), []byte(body), 0644))
}

func TestCVERuleKnown(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	dir := t.TempDir()
	tm.setVulnRuleDir(dir)

	require.False(t, tm.cveRuleKnown("CVE-1", "zh")) // readable but empty rule dir
	writeCVETestRule(t, dir, "CVE-1")
	require.True(t, tm.cveRuleKnown("CVE-1", "zh"))
	require.False(t, tm.cveRuleKnown("CVE-404", "zh"))
	// A missing language variant cannot be verified; do not block the re-verify.
	require.True(t, tm.cveRuleKnown("CVE-404", "en"))
}

func TestReverifyRejectsUnknownCVE(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	tm.setVulnRuleDir(t.TempDir())

	src := &database.Session{ID: "s1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan, Content: "x", Status: TaskStatusDone, RescanKind: "normal"}
	require.NoError(t, tm.taskStore.CreateSession(src))
	require.NoError(t, tm.taskStore.StoreEvent("m1", "s1", "resultUpdate", resultEvent("http://t", "Ollama:web:0.1.18", "CVE-404"), 1))

	_, err := tm.ReverifyFinding("s1", "alice", "t", 0, "")
	require.ErrorContains(t, err, "规则库中不存在 CVE-404")
}

func TestReverifyDispatchFailureConcludes(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	dir := t.TempDir()
	tm.setVulnRuleDir(dir)
	writeCVETestRule(t, dir, "CVE-1")

	src := &database.Session{ID: "s1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan, Content: "x", Status: TaskStatusDone, RescanKind: "normal"}
	require.NoError(t, tm.taskStore.CreateSession(src))
	require.NoError(t, tm.taskStore.StoreEvent("m1", "s1", "resultUpdate", resultEvent("http://t", "Ollama:web:0.1.18", "CVE-1"), 1))

	_, err := tm.ReverifyFinding("s1", "alice", "t", 0, "")
	require.Error(t, err) // no agent available

	msgs, err := tm.taskStore.GetSessionEventsByType("s1", "reverifyResult")
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	var ev ReverifyResultEvent
	require.NoError(t, json.Unmarshal(msgs[0].EventData, &ev))
	require.Equal(t, "error", ev.Result.State)
	require.Equal(t, "复验任务下发失败", ev.Result.Message)
}

func TestConcludeReverifyConcurrent(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()

	src := &database.Session{ID: "src1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan, Content: "x", Status: TaskStatusDone, RescanKind: "normal"}
	require.NoError(t, tm.taskStore.CreateSession(src))
	newDerivedReverify(t, tm, "der1", "src1")

	const callers = 8
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				tm.maybeFinishReverify("der1", "resultUpdate", resultEvent("http://t", "Ollama:web:0.1.18", "CVE-1"))
			} else {
				tm.concludeReverify("der1", "error", "agent down", false)
			}
		}(i)
	}
	wg.Wait()

	msgs, err := tm.taskStore.GetSessionEventsByType("src1", "reverifyResult")
	require.NoError(t, err)
	require.Len(t, msgs, 1)
}

func TestConcludeReverifyDeletesDerivedMessages(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()

	src := &database.Session{ID: "src1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan, Content: "x", Status: TaskStatusDone, RescanKind: "normal"}
	require.NoError(t, tm.taskStore.CreateSession(src))
	newDerivedReverify(t, tm, "der1", "src1")
	require.NoError(t, tm.taskStore.StoreEvent("child-msg", "der1", "statusUpdate", map[string]interface{}{"x": 1}, 1))

	require.True(t, tm.concludeReverify("der1", "error", "x", false))

	msgs, err := tm.taskStore.GetSessionEventsByType("der1", "statusUpdate")
	require.NoError(t, err)
	require.Empty(t, msgs) // derived messages are removed with the row
}

func TestFailOrphanedReverifyRecoversTerminalRow(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()

	src := &database.Session{ID: "src1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan, Content: "x", Status: TaskStatusDone, RescanKind: "normal"}
	require.NoError(t, tm.taskStore.CreateSession(src))
	params := []byte(`{"reverify_target":"http://t","reverify_cve":"CVE-1"}`)

	// A terminal leftover with no conclusion (a claim that failed): the sweep
	// must still conclude instead of silently dropping it.
	require.NoError(t, tm.taskStore.CreateSession(&database.Session{
		ID: "der1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan,
		Status: TaskStatusDone, RescanKind: "reverify", ParentSessionID: "src1", Params: params,
	}))
	// A terminal leftover that already has a conclusion must not produce a second.
	require.NoError(t, tm.taskStore.CreateSession(&database.Session{
		ID: "der2", Username: "alice", TaskType: agent.TaskTypeAIInfraScan,
		Status: TaskStatusTerminated, RescanKind: "reverify", ParentSessionID: "src1", Params: params,
	}))
	done := ReverifyResultEvent{
		ID: "ev2", Type: "reverifyResult", Timestamp: 2, SessionID: "src1",
		Result: ReverifyResult{State: "error", Target: "http://t", CVE: "CVE-1", DerivedSessionID: "der2"},
	}
	require.NoError(t, tm.taskStore.StoreEvent(done.ID, "src1", "reverifyResult", done, done.Timestamp))

	tm.FailOrphanedReverifies()

	msgs, err := tm.taskStore.GetSessionEventsByType("src1", "reverifyResult")
	require.NoError(t, err)
	require.Len(t, msgs, 2) // der1 concluded by the sweep, der2 not duplicated
	_, err = tm.taskStore.GetSession("der2")
	require.Error(t, err) // leftover removed
}

func TestResetPendingChildrenUnblocksRescan(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()

	src := &database.Session{ID: "s1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan, Content: "x", Status: TaskStatusDone, RescanKind: "normal"}
	require.NoError(t, tm.taskStore.CreateSession(src))
	require.NoError(t, tm.taskStore.CreateSession(&database.Session{
		ID: "c1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan, Content: "x",
		Status: TaskStatusTodo, RescanKind: "normal", ParentSessionID: "s1",
	}))

	active, err := tm.taskStore.HasActiveChild("s1", "normal")
	require.NoError(t, err)
	require.True(t, active)

	require.NoError(t, tm.taskStore.ResetPendingChildren())
	active, err = tm.taskStore.HasActiveChild("s1", "normal")
	require.NoError(t, err)
	require.False(t, active)

	status, err := tm.taskStore.GetSessionStatus("c1")
	require.NoError(t, err)
	require.Equal(t, TaskStatusError, status)
}

func TestReverifyRejectsDuplicateActiveFinding(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	dir := t.TempDir()
	tm.setVulnRuleDir(dir)
	writeCVETestRule(t, dir, "CVE-1")

	src := &database.Session{ID: "s1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan, Content: "x", Status: TaskStatusDone, RescanKind: "normal"}
	require.NoError(t, tm.taskStore.CreateSession(src))
	require.NoError(t, tm.taskStore.StoreEvent("m1", "s1", "resultUpdate", resultEvent("http://t", "Ollama:web:0.1.18", "CVE-1"), 1))
	require.NoError(t, tm.taskStore.CreateSession(&database.Session{
		ID: "der1", Username: "alice", TaskType: agent.TaskTypeAIInfraScan,
		Status: TaskStatusDoing, RescanKind: "reverify", ParentSessionID: "s1",
		Params: []byte(`{"reverify_target":"http://t","reverify_cve":"CVE-1"}`),
	}))

	_, err := tm.ReverifyFinding("s1", "alice", "t", 0, "")
	require.ErrorContains(t, err, "已有正在执行的复验任务")
}

func TestCVERuleKnownSlowPathFilename(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	dir := t.TempDir()
	tm.setVulnRuleDir(dir)

	// Rule files are usually named after the CVE, but not always (GHSA-*.json.yaml).
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "dask"), 0755))
	body := "info:\n  name: dask\n  cve: CVE-2021-42343\nrule: version < \"1.0\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "dask", "GHSA-hwqr-f3v9-hwxr.json.yaml"), []byte(body), 0644))

	require.True(t, tm.cveRuleKnown("CVE-2021-42343", "zh"))
}

func TestCVERuleKnownToleratesBrokenFile(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	dir := t.TempDir()
	tm.setVulnRuleDir(dir)
	writeCVETestRule(t, dir, "CVE-1")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "broken.yaml"), []byte("info: [unclosed"), 0644))

	require.True(t, tm.cveRuleKnown("CVE-1", "zh"))  // fast path, filename match
	require.False(t, tm.cveRuleKnown("CVE-2", "zh")) // slow path skips the broken file

	// A file named after the CVE but carrying a different cve field must not
	// count as that rule (the agent's loader would not match it either).
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "comp2"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "comp2", "CVE-9.yaml"),
		[]byte("info:\n  name: comp2\n  cve: CVE-OTHER\n"), 0644))
	require.False(t, tm.cveRuleKnown("CVE-9", "zh"))
}
