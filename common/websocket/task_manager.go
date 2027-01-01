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

package websocket

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Tencent/AI-Infra-Guard/common/agent"
	"github.com/google/uuid"

	"github.com/Tencent/AI-Infra-Guard/pkg/database"
	"github.com/Tencent/AI-Infra-Guard/pkg/vulstruct"
	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"
	"trpc.group/trpc-go/trpc-go/log"
)

// 任务管理器相关数据结构

const (
	WSMsgTypeTaskAssign = "task_assign" // 任务分配

	// 任务状态常量
	TaskStatusTodo       = "todo"  // 待执行
	TaskStatusDoing      = "doing" // 执行中
	TaskStatusDone       = "done"  // 已完成
	TaskStatusError      = "error"
	TaskStatusTerminated = "terminated" // 已终止
)

type TaskManager struct {
	mu              sync.RWMutex
	tasks           map[string]*TaskCreateRequest // sessionId -> 任务请求
	agentManager    *AgentManager                 // 新增：引用 AgentManager
	taskStore       *database.TaskStore           // 新增：引用 TaskStore
	modelStore      *database.ModelStore          // 新增：引用 ModelStore
	fileConfig      *FileUploadConfig             // 新增：文件上传配置
	sseManager      *SSEManager                   // 新增：SSE管理器
	dispatchCounter uint64                        // round-robin 计数器（原子操作）
	derivedMu       sync.Mutex                    // 串行化重扫/复验任务的检查与创建
	vulnRuleDir     string                        // 漏洞规则目录，复验前校验 CVE 是否仍存在
}

func NewTaskManager(agentManager *AgentManager, taskStore *database.TaskStore, modelStore *database.ModelStore, fileConfig *FileUploadConfig, sseManager *SSEManager) *TaskManager {
	if fileConfig == nil {
		fileConfig = DefaultFileUploadConfig()
	}
	if sseManager == nil {
		sseManager = NewSSEManager()
	}
	return &TaskManager{
		tasks:        make(map[string]*TaskCreateRequest),
		agentManager: agentManager, // 注入 AgentManager
		taskStore:    taskStore,    // 注入 TaskStore
		modelStore:   modelStore,   // 注入 ModelStore
		fileConfig:   fileConfig,   // 注入文件上传配置
		sseManager:   sseManager,   // 注入SSE管理器
		vulnRuleDir:  "data/vuln",  // 与服务端知识库相同的规则源
	}
}

// setVulnRuleDir sets the vulnerability rule directory agents load from. An
// empty value keeps the default.
func (tm *TaskManager) setVulnRuleDir(dir string) {
	if strings.TrimSpace(dir) != "" {
		tm.vulnRuleDir = dir
	}
}

// 添加任务
func (tm *TaskManager) AddTask(req *TaskCreateRequest, traceID string) error {
	log.Infof("开始添加任务: trace_id=%s, sessionId=%s, taskType=%s, username=%s", traceID, req.SessionID, req.Task, req.Username)

	// 监控相关代码已移除

	// 1. 先检查数据库中是否已存在相同的sessionId
	existingSession, err := tm.taskStore.GetSession(req.SessionID)
	if err == nil && existingSession != nil {
		log.Errorf("任务已存在: trace_id=%s, sessionId=%s, username=%s", traceID, req.SessionID, req.Username)
		return fmt.Errorf("任务已存在，sessionId: %s", req.SessionID)
	}

	// 2. 预存任务到数据库（状态为todo，assigned_agent为空）
	session := &database.Session{
		ID:             req.SessionID,
		Username:       req.Username,
		Title:          tm.generateTaskTitle(req),
		TaskType:       req.Task,
		Content:        req.Content,
		Params:         mustMarshalJSON(req.Params),
		Attachments:    mustMarshalJSON(req.Attachments),
		Status:         TaskStatusDoing,
		AssignedAgent:  "", // 预存时为空
		CountryIsoCode: req.CountryIsoCode,
		Share:          true,
		RescanKind:     "normal",
	}

	err = tm.taskStore.CreateSession(session)
	if err != nil {
		log.Errorf("预存任务到数据库失败: trace_id=%s, sessionId=%s, error=%v", traceID, req.SessionID, err)
		return fmt.Errorf("预存任务失败: %v", err)
	}

	log.Infof("任务预存成功: trace_id=%s, sessionId=%s", traceID, req.SessionID)

	// 3. 等待SSE连接建立
	timeout := 100 * time.Second
	start := time.Now()
	for time.Since(start) < timeout {
		if tm.sseManager.HasConnection(req.SessionID) {
			break // 连接已建立
		}
		time.Sleep(500 * time.Millisecond) // 每50ms检查一次
	}

	if !tm.sseManager.HasConnection(req.SessionID) {
		// SSE连接超时，清理预存的任务
		tm.cleanupFailedTask(req.SessionID, traceID)
		log.Errorf("SSE连接建立超时: trace_id=%s, sessionId=%s, username=%s, timeout=%v", traceID, req.SessionID, req.Username, timeout)
		return fmt.Errorf("SSE连接建立超时，请重试，sessionId: %s", req.SessionID)
	}

	// 4. 存储任务到内存（dispatchTask需要从内存中获取任务）
	tm.mu.Lock()
	tm.tasks[req.SessionID] = req
	tm.mu.Unlock()

	// 5. 尝试分发任务
	err = tm.dispatchTask(req.SessionID, traceID)
	if err != nil {
		// 分发失败，清理内存和数据库中的预存内容
		tm.cleanupFailedTask(req.SessionID, traceID)
		log.Errorf("任务分发失败: trace_id=%s, sessionId=%s, error=%v", traceID, req.SessionID, err)
		return fmt.Errorf("任务分发失败: %v", err)
	}

	log.Infof("任务添加成功: trace_id=%s, sessionId=%s, taskType=%s", traceID, req.SessionID, req.Task)
	return nil
}

// 一键添加任务并执行
func (tm *TaskManager) AddTaskApi(req *TaskCreateRequest) error {
	// 1. 先检查数据库中是否已存在相同的sessionId
	existingSession, err := tm.taskStore.GetSession(req.SessionID)
	if err == nil && existingSession != nil {
		return fmt.Errorf("任务已存在，sessionId: %s", req.SessionID)
	}

	// 2. 没有可用 Agent 时不要先落库，否则 API 返回失败却留下 todo 任务。
	availableAgents := tm.agentManager.GetAvailableAgents()
	if len(availableAgents) == 0 {
		return fmt.Errorf("没有可用的Agent")
	}

	// 3. 预存任务到数据库（状态为todo，assigned_agent为空）
	session := &database.Session{
		ID:             req.SessionID,
		Username:       req.Username,
		Title:          tm.generateTaskTitle(req),
		TaskType:       req.Task,
		Content:        req.Content,
		Params:         mustMarshalJSON(req.Params),
		Attachments:    mustMarshalJSON(req.Attachments),
		Status:         TaskStatusTodo,
		AssignedAgent:  "", // 预存时为空
		CountryIsoCode: req.CountryIsoCode,
		Share:          true,
		RescanKind:     "normal",
	}
	err = tm.taskStore.CreateSession(session)
	if err != nil {
		return fmt.Errorf("预存任务失败: %v", err)
	}

	// 4. 选择 Agent（round-robin 策略：轮询所有可用 Agent，均匀分配任务）
	idxApi := atomic.AddUint64(&tm.dispatchCounter, 1) - 1
	selectedAgent := availableAgents[idxApi%uint64(len(availableAgents))]

	// 5. 更新session的assigned_agent和开始时间
	err = tm.taskStore.UpdateSessionAssignedAgent(req.SessionID, selectedAgent.agentID)
	if err != nil {
		tm.cleanupFailedTask(req.SessionID, "")
		return fmt.Errorf("无法更新session的assigned_agent")
	}

	// 6. 构造任务分配消息
	taskMsg := WSMessage{
		Type: WSMsgTypeTaskAssign,
		Content: TaskContent{
			SessionID:      req.SessionID,
			TaskType:       req.Task,
			Content:        req.Content,
			Params:         req.Params,
			Attachments:    req.Attachments,
			Timeout:        3600,
			CountryIsoCode: req.CountryIsoCode,
		},
	}

	// 7. 直接发送给 Agent（简化：无重试，无额外健康检查）
	selectedAgent.stateMu.RLock()
	agentID := selectedAgent.agentID
	selectedAgent.stateMu.RUnlock()

	// 直接发送
	err = selectedAgent.writeJSON(taskMsg)
	if err != nil {
		tm.cleanupFailedTask(req.SessionID, "")
		return fmt.Errorf("下发任务给 %s 失败: %v", agentID, err)
	}

	log.Infof("任务分发成功:  sessionId=%s, agentId=%s", req.SessionID, agentID)
	return nil
}

// cleanupFailedTask 清理失败的任务（内存和数据库）
func (tm *TaskManager) cleanupFailedTask(sessionId string, traceID string) {
	log.Infof("开始清理失败任务: trace_id=%s, sessionId=%s", traceID, sessionId)

	// 清理内存中的任务
	tm.mu.Lock()
	delete(tm.tasks, sessionId)
	tm.mu.Unlock()

	// 清理数据库中的预存任务
	err := tm.taskStore.DeleteSession(sessionId)
	if err != nil {
		log.Errorf("清理数据库中的失败任务失败: trace_id=%s, sessionId=%s, error=%v", traceID, sessionId, err)
	} else {
		log.Infof("失败任务清理完成: trace_id=%s, sessionId=%s", traceID, sessionId)
	}

	// 任务创建失败时前端可能已经建立 SSE；不关闭会让客户端一直等待。
	tm.CloseSSESession(sessionId)
}

// 获取任务
func (tm *TaskManager) GetTask(sessionId string) (*TaskCreateRequest, bool) {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	task, ok := tm.tasks[sessionId]
	return task, ok
}

// 新增：任务分发方法（简化版本，减少死锁风险）
func (tm *TaskManager) dispatchTask(sessionId string, traceID string) error {
	log.Infof("开始分发任务: trace_id=%s, sessionId=%s", traceID, sessionId)

	// 1. 获取任务
	task, exists := tm.GetTask(sessionId)
	if !exists {
		log.Errorf("任务不存在: trace_id=%s, sessionId=%s", traceID, sessionId)
		return fmt.Errorf("任务不存在")
	}

	// 2. 获取可用 Agent（简化：不做额外健康检查）
	availableAgents := tm.agentManager.GetAvailableAgents()
	if len(availableAgents) == 0 {
		log.Warnf("没有可用的Agent: trace_id=%s, sessionId=%s", traceID, sessionId)
		return fmt.Errorf("没有可用的Agent")
	}

	log.Infof("找到可用Agent数量: trace_id=%s, sessionId=%s, count=%d", traceID, sessionId, len(availableAgents))

	// 3. 选择 Agent（round-robin 策略：轮询所有可用 Agent，均匀分配任务）
	idxDisp := atomic.AddUint64(&tm.dispatchCounter, 1) - 1
	selectedAgent := availableAgents[idxDisp%uint64(len(availableAgents))]
	log.Infof("选择Agent (round-robin): trace_id=%s, sessionId=%s, agentId=%s, idx=%d", traceID, sessionId, selectedAgent.agentID, idxDisp)

	// 4. 更新session的assigned_agent和开始时间
	err := tm.taskStore.UpdateSessionAssignedAgent(task.SessionID, selectedAgent.agentID)
	if err != nil {
		log.Errorf("无法更新session的assigned_agent: trace_id=%s, sessionId=%s, agentId=%s, error=%v", traceID, task.SessionID, selectedAgent.agentID, err)
		return fmt.Errorf("无法更新session的assigned_agent")
	}

	// 5. 处理params中的modelid，获取模型信息
	enhancedParams := make(map[string]interface{})
	for k, v := range task.Params {
		enhancedParams[k] = v
	}
	addModel := func(modelId string) (*database.ModelParams, error) {
		model, err := tm.modelStore.GetModel(modelId)
		if err != nil {
			// 检查是否是记录不存在的错误
			if err.Error() == "record not found" {
				log.Errorf("模型不存在: trace_id=%s, sessionId=%s, modelID=%s", traceID, sessionId, modelId)
				return nil, fmt.Errorf("模型ID '%s' 不存在，请检查模型配置", modelId)
			}
			log.Errorf("获取模型信息失败: trace_id=%s, sessionId=%s, modelID=%s, error=%v", traceID, sessionId, modelId, err)
			return nil, fmt.Errorf("获取模型信息失败: %v", err)
		}
		// 测试模型是否有效
		//ai := models.NewOpenAI(model.Token, model.ModelName, model.BaseURL)
		//err = ai.Vaild(context.Background())
		//if err != nil {
		//	log.Errorf("模型无效: trace_id=%s, sessionId=%s, modelID=%s, error=%v", traceID, sessionId, modelId, err)
		//	return nil, fmt.Errorf("模型无效: %v", err)
		//}
		p := database.ModelParams{
			Model:   model.ModelName,
			Token:   model.Token,
			BaseUrl: model.BaseURL,
			Limit:   model.Limit,

			ExtraHeaders: model.ExtraHeaders,
			ExtraBody:    model.ExtraBody,
		}
		return &p, nil
	}
	if task.Params != nil {
		if modelID, exists := task.Params["model_id"]; exists {
			log.Infof("找到模型ID: trace_id=%s, sessionId=%s, modelID=%v", traceID, sessionId, modelID)
			switch v := modelID.(type) {
			case string:
				modelInfo, err := addModel(v)
				if err != nil {
					return err
				}
				enhancedParams["model"] = modelInfo
			case []interface{}:
				modelsList := make([]*database.ModelParams, 0)
				log.Infof("找到多个模型ID: trace_id=%s, sessionId=%s, modelID=%v", traceID, sessionId, v)
				for _, vv := range v {
					vv, ok := vv.(string)
					if !ok {
						log.Errorf("无效的模型ID类型: trace_id=%s, sessionId=%s, modelID=%v", traceID, sessionId, vv)
						continue
					}
					modelInfo, err := addModel(vv)
					if err != nil {
						return err
					}
					modelsList = append(modelsList, modelInfo)
				}
				enhancedParams["model"] = modelsList
			default:
				log.Errorf("无效的模型ID类型: trace_id=%s, sessionId=%s, modelID=%v", traceID, sessionId, v)
			}
		}
		if evalModelStr, exists := task.Params["eval_model_id"]; exists {
			evalModelId, ok := evalModelStr.(string)
			if ok {
				evalModelInfo, err := addModel(evalModelId)
				if err != nil {
					return err
				}
				enhancedParams["eval_model"] = evalModelInfo
			}
		}
		// 处理agent_id，将其转换为agent_data(yaml文本)
		if agentIdStr, exists := task.Params["agent_id"]; exists {
			agentId, ok := agentIdStr.(string)
			if ok && agentId != "" {
				log.Infof("找到AgentID: trace_id=%s, sessionId=%s, agentID=%s", traceID, sessionId, agentId)
				// 使用任务的用户名读取配置，如果为空则使用公共用户
				username := task.Username
				if username == "" {
					username = PublicUser
				}
				agentData, err := readAgentConfigContent(username, agentId)
				if err != nil {
					log.Errorf("获取Agent配置失败: trace_id=%s, sessionId=%s, agentID=%s, error=%v", traceID, sessionId, agentId, err)
					return fmt.Errorf("获取Agent配置 '%s' 失败: %v", agentId, err)
				}
				enhancedParams["agent_data"] = string(agentData)
			}
		}
	}

	// 6. 构造任务分配消息
	taskMsg := WSMessage{
		Type: WSMsgTypeTaskAssign,
		Content: TaskContent{
			SessionID:      task.SessionID,
			TaskType:       task.Task,
			Content:        task.Content,
			Params:         enhancedParams,
			Attachments:    task.Attachments,
			Timeout:        3600,
			CountryIsoCode: task.CountryIsoCode,
		},
	}
	log.Infof("任务分配消息: trace_id=%s, sessionId=%s, taskMsg=%+v", traceID, sessionId, taskMsg)

	// 7. 直接发送给 Agent（简化：无重试，无额外健康检查）
	selectedAgent.stateMu.RLock()
	agentID := selectedAgent.agentID
	isActive := selectedAgent.isActive
	selectedAgent.stateMu.RUnlock()

	if !isActive {
		log.Errorf("选中的Agent已不活跃: trace_id=%s, sessionId=%s, agentId=%s", traceID, sessionId, agentID)
		// 重置assigned_agent
		tm.taskStore.UpdateSessionAssignedAgent(task.SessionID, "")
		return fmt.Errorf("选中的Agent已不活跃: %s", agentID)
	}

	// 直接发送
	err = selectedAgent.writeJSON(taskMsg)
	if err != nil {
		log.Errorf("下发任务给Agent失败: trace_id=%s, sessionId=%s, agentId=%s, error=%v", traceID, task.SessionID, agentID, err)
		return fmt.Errorf("下发任务给 %s 失败: %v", agentID, err)
	}

	log.Infof("任务分发成功: trace_id=%s, sessionId=%s, agentId=%s", traceID, task.SessionID, agentID)
	return nil
}

// HandleAgentEvent 处理来自Agent的事件
// findingAt returns the index-th (target_url, cve, component) triple in a stored
// resultUpdate. component is the fingerprint name the vulnerability rule was
// matched against, used later to tell "same component, not vulnerable" from
// "something else answered this URL".
func findingAt(eventData []byte, index int) (string, string, string, error) {
	if index < 0 {
		return "", "", "", fmt.Errorf("finding 索引无效")
	}
	var env struct {
		Result struct {
			Results []struct {
				TargetURL       string `json:"target_url"`
				Fingerprint     string `json:"fingerprint"`
				Vulnerabilities []struct {
					CVE  string `json:"cve"`
					Name string `json:"name"`
				} `json:"vulnerabilities"`
			} `json:"results"`
		} `json:"result"`
	}
	if err := json.Unmarshal(eventData, &env); err != nil {
		return "", "", "", fmt.Errorf("结果解析失败")
	}
	k := 0
	for _, r := range env.Result.Results {
		for _, v := range r.Vulnerabilities {
			if k == index {
				component := v.Name
				if component == "" {
					component = fingerprintComponentName(r.Fingerprint)
				}
				return r.TargetURL, v.CVE, component, nil
			}
			k++
		}
	}
	return "", "", "", fmt.Errorf("finding 索引越界")
}

// fingerprintComponentName extracts the leading fingerprint name from a
// concatenated Name[:Type][:Version] fingerprint string.
func fingerprintComponentName(fp string) string {
	name := strings.TrimSpace(strings.SplitN(fp, ":", 2)[0])
	return name
}

// reverifyVersionRe matches a dotted version token (e.g. "1.18"); the only
// positive version evidence the fingerprint string reliably exposes.
var reverifyVersionRe = regexp.MustCompile(`\d+\.\d+`)

// componentVersionRe matches "<component>[:type]:<version>" inside the
// concatenated fingerprint string, so a version belonging to a different
// component on the same target is not mistaken for this component's version.
func componentVersionRe(component string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)` + regexp.QuoteMeta(component) + `(?::[^:]*)?:\d+\.\d+`)
}

// classifyReverify decides the tri-state of a re-run from a derived AI-Infra-Scan
// result. It needs positive evidence. reproduced: the target was scanned, the
// CVE rule matched again, and the matching fingerprint carries a version.
// fixed: the same component is still identified with a version but the CVE is
// gone. Everything else (target not scanned, fingerprint missing or versionless,
// a different component now answers the URL, AI-derived source) is error. "No
// entry" means the target was not scanned.
func classifyReverify(event interface{}, target, cve, component string, usedAI bool) (string, bool, string) {
	raw, err := json.Marshal(event)
	if err != nil {
		return "error", false, "结果解析失败"
	}
	var env struct {
		Result struct {
			Results []struct {
				TargetURL       string `json:"target_url"`
				Fingerprint     string `json:"fingerprint"`
				Vulnerabilities []struct {
					CVE string `json:"cve"`
				} `json:"vulnerabilities"`
			} `json:"results"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return "error", false, "结果解析失败"
	}
	found := false
	fp := ""
	hasCVE := false
	cveFP := ""
	for _, r := range env.Result.Results {
		if r.TargetURL != target {
			continue
		}
		found = true
		if fp == "" {
			fp = r.Fingerprint
		}
		for _, v := range r.Vulnerabilities {
			if v.CVE == cve {
				hasCVE = true
				cveFP = r.Fingerprint
			}
		}
	}
	if !found {
		return "error", false, "目标未出现在复验结果(不可达或扫描失败)"
	}
	if fp == "" {
		return "error", false, "目标可达但未识别指纹，无法判定"
	}
	hasVersion := func(fingerprint string) bool {
		if component == "" {
			return reverifyVersionRe.MatchString(fingerprint)
		}
		return componentVersionRe(component).MatchString(fingerprint)
	}
	if hasCVE {
		// Judge version evidence on the entry that actually reported the CVE;
		// another entry for the same target may legitimately carry no version.
		if !hasVersion(cveFP) {
			return "error", false, "指纹无版本信息，无法确定性判定"
		}
		return "reproduced", true, ""
	}
	if usedAI {
		return "error", false, "源含模型分析结果，无法确认已修复"
	}
	// An absent CVE is only a fix if the re-run still identified the component
	// the rule was matched against. If a proxy/login page or another fingerprint
	// now answers the URL (or the fingerprint rule was edited away), absence of
	// the CVE proves nothing.
	if component != "" && !strings.Contains(strings.ToLower(fp), strings.ToLower(component)) {
		return "error", false, "复验未识别到原组件(" + component + ")，无法确认修复"
	}
	if !hasVersion(fp) {
		return "error", false, "指纹无版本信息，无法确认修复"
	}
	return "fixed", false, ""
}

// parseReverifyParams reads the re-verify metadata stored on the derived task.
func parseReverifyParams(params datatypes.JSON) (target, cve, component string, usedAI bool) {
	var p map[string]interface{}
	if len(params) > 0 {
		_ = json.Unmarshal(params, &p)
	}
	target, _ = p["reverify_target"].(string)
	cve, _ = p["reverify_cve"].(string)
	component, _ = p["reverify_component"].(string)
	usedAI, _ = p["reverify_used_ai"].(bool)
	return target, cve, component, usedAI
}

func newReverifyResultEvent(sourceID, derivedID, target, cve, state, message string, reproduced bool) ReverifyResultEvent {
	return ReverifyResultEvent{
		ID:        generateEventID(),
		Type:      "reverifyResult",
		Timestamp: time.Now().Unix(),
		SessionID: sourceID,
		Result: ReverifyResult{
			State:            state,
			Reproduced:       reproduced,
			Target:           target,
			CVE:              cve,
			DerivedSessionID: derivedID,
			Message:          message,
		},
	}
}

// reverifyConclusionMessage is the TaskMessage the store writes atomically with
// the claim.
func reverifyConclusionMessage(event ReverifyResultEvent) *database.TaskMessage {
	data, _ := json.Marshal(event)
	return &database.TaskMessage{
		ID:        event.ID,
		SessionID: event.SessionID,
		Type:      "reverifyResult",
		EventData: datatypes.JSON(data),
		Timestamp: event.Timestamp,
	}
}

// sendReverifyEvent pushes an already-persisted conclusion to an open SSE
// connection. The DB write happened with the claim, so a missing connection is
// not an error.
func (tm *TaskManager) sendReverifyEvent(sourceID string, event ReverifyResultEvent) {
	if err := tm.sseManager.SendEvent(event.ID, sourceID, "reverifyResult", event); err != nil {
		if strings.Contains(err.Error(), "连接不存在") {
			log.Debugf("SSE连接已关闭，跳过复验结论推送: sessionId=%s", sourceID)
		} else {
			log.Errorf("推送复验结论失败: sessionId=%s, error=%v", sourceID, err)
		}
	}
}

// concludeReverify finalizes a derived re-verify task with a fixed conclusion
// (termination, dispatch failure, agent disconnect, restart). The store claim
// guarantees the conclusion is written at most once even if several terminal
// paths race.
func (tm *TaskManager) concludeReverify(derivedID, state, message string, reproduced bool) bool {
	var event ReverifyResultEvent
	sourceID, conclusion, claimed, err := tm.taskStore.ConcludeReverify(derivedID,
		func(sourceID string, params datatypes.JSON) *database.TaskMessage {
			target, cve, _, _ := parseReverifyParams(params)
			event = newReverifyResultEvent(sourceID, derivedID, target, cve, state, message, reproduced)
			return reverifyConclusionMessage(event)
		})
	if err != nil {
		log.Errorf("结束复验任务失败: sessionId=%s, error=%v", derivedID, err)
		return false
	}
	if !claimed {
		return false
	}
	tm.cleanupTask(derivedID)
	if conclusion != nil {
		tm.sendReverifyEvent(sourceID, event)
	}
	return true
}

// maybeFinishReverify is called from terminal event handlers. If this session is
// a re-verify derived task, it classifies the event and writes exactly one
// conclusion onto the source session. It returns true when the session was a
// re-verify task (and has been removed), so the caller can skip the normal
// status-update/cleanup path.
func (tm *TaskManager) maybeFinishReverify(sessionId, eventType string, event interface{}) bool {
	kind, parentID, err := tm.taskStore.GetSessionReverifyMeta(sessionId)
	if err != nil || kind != "reverify" || parentID == "" {
		// Normal task, or the row is unreadable: let the normal terminal path run.
		return false
	}
	var payload ReverifyResultEvent
	sourceID, conclusion, claimed, err := tm.taskStore.ConcludeReverify(sessionId,
		func(sourceID string, params datatypes.JSON) *database.TaskMessage {
			target, cve, component, usedAI := parseReverifyParams(params)
			state := "error"
			reproduced := false
			message := "派生复验任务执行失败"
			if eventType == "resultUpdate" {
				state, reproduced, message = classifyReverify(event, target, cve, component, usedAI)
			}
			payload = newReverifyResultEvent(sourceID, sessionId, target, cve, state, message, reproduced)
			return reverifyConclusionMessage(payload)
		})
	if err != nil {
		// Do not let the caller mark the derived row terminal: a transient claim
		// failure must stay retryable (next event, agent disconnect or restart).
		log.Errorf("结束复验任务失败: sessionId=%s, error=%v", sessionId, err)
		return true
	}
	if !claimed {
		return false
	}
	tm.cleanupTask(sessionId)
	if conclusion != nil {
		tm.sendReverifyEvent(sourceID, payload)
	}
	return true
}

// cveRuleKnown reports whether the CVE still exists in the vulnerability rule
// set agents load for the task language. A deterministic re-run can only report
// a CVE whose rule is still present; without this check, removing/renaming the
// rule would turn "not reproduced" into a false "fixed". When the rule
// directory cannot be read the check is skipped (returns true) so a legitimate
// re-verify is not blocked.
func (tm *TaskManager) cveRuleKnown(cve, lang string) bool {
	if cve == "" {
		return false
	}
	dir := strings.TrimSpace(tm.vulnRuleDir)
	if dir == "" {
		dir = "data/vuln"
	}
	if strings.EqualFold(strings.TrimSpace(lang), "en") {
		dir = strings.TrimRight(dir, "/\\") + "_en"
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		log.Warnf("漏洞规则目录不可用，跳过 CVE 存在性校验: dir=%s", dir)
		return true
	}
	// Fast path: rule files are named after the CVE in the common case. Read the
	// matched file so an empty or malformed rule is not treated as present.
	if path := ruleFileNamed(dir, cve); path != "" {
		if body, readErr := os.ReadFile(path); readErr == nil {
			if vul, parseErr := vulstruct.ReadVersionVul(body); parseErr == nil && strings.EqualFold(vul.Info.CVEName, cve) {
				return true
			}
		}
	}
	// Slow path: a few rules live in files named differently (e.g.
	// GHSA-*.json.yaml). Parse per file and skip malformed ones, matching the
	// agent's remote loader instead of disabling the check for one bad file.
	if ruleContentsContainCVE(dir, cve) {
		return true
	}
	return false
}

func ruleFileNamed(dir, cve string) string {
	match := ""
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if match != "" || err != nil || d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".yaml") {
			return nil
		}
		if strings.EqualFold(strings.TrimSuffix(d.Name(), filepath.Ext(d.Name())), cve) {
			match = path
			return fs.SkipAll
		}
		return nil
	})
	return match
}

func ruleContentsContainCVE(dir, cve string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if found || err != nil || d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".yaml") {
			return nil
		}
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		vul, parseErr := vulstruct.ReadVersionVul(body)
		if parseErr != nil {
			return nil
		}
		if strings.EqualFold(vul.Info.CVEName, cve) {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

func (tm *TaskManager) removeFiles(paths []string) {
	for _, p := range paths {
		_ = os.Remove(p)
	}
}

// copyAttachmentsShadow copies each source attachment to a fresh secure name so
// that deleting either the source or the derived task cannot break the other.
func (tm *TaskManager) copyAttachmentsShadow(urls []string) ([]string, []string, error) {
	newNames := make([]string, 0, len(urls))
	copied := make([]string, 0, len(urls))
	for _, u := range urls {
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		name := filepath.Base(u)
		src := filepath.Join(tm.fileConfig.UploadDir, name)
		data, err := os.ReadFile(src)
		if err != nil {
			tm.removeFiles(copied)
			return nil, nil, fmt.Errorf("源附件缺失: %s", name)
		}
		newName := generateSecureFileName(name)
		dst := filepath.Join(tm.fileConfig.UploadDir, newName)
		if err := os.WriteFile(dst, data, 0644); err != nil {
			_ = os.Remove(dst)
			tm.removeFiles(copied)
			return nil, nil, fmt.Errorf("复制附件失败: %v", err)
		}
		newNames = append(newNames, newName)
		copied = append(copied, dst)
	}
	return newNames, copied, nil
}

// RescanTask re-dispatches a finished task from its stored request.
func (tm *TaskManager) RescanTask(sourceID, username, traceID string, overrides map[string]interface{}, newSessionID string) (string, error) {
	source, err := tm.taskStore.GetSession(sourceID)
	if err != nil {
		return "", fmt.Errorf("任务不存在")
	}
	if source.Username != username {
		return "", fmt.Errorf("无权限")
	}
	if !isTerminalTaskStatus(source.Status) {
		return "", fmt.Errorf("任务进行中，无法重扫")
	}
	if source.RescanKind == "reverify" {
		return "", fmt.Errorf("派生复验任务不支持重扫")
	}

	srcParams := make(map[string]interface{})
	if len(source.Params) > 0 {
		_ = json.Unmarshal(source.Params, &srcParams)
	}
	content := source.Content
	if overrides != nil {
		if c, ok := overrides["content"].(string); ok && c != "" {
			content = c
		}
		if p, ok := overrides["params"].(map[string]interface{}); ok {
			for k, v := range p {
				srcParams[k] = v
			}
		}
	}

	var srcAtts []string
	if len(source.Attachments) > 0 {
		_ = json.Unmarshal(source.Attachments, &srcAtts)
	}
	newAtts, copied, err := tm.copyAttachmentsShadow(srcAtts)
	if err != nil {
		return "", err
	}
	if newAtts == nil {
		newAtts = []string{}
	}

	if newSessionID == "" {
		newSessionID = uuid.NewString()
	}
	if !isValidSessionID(newSessionID) {
		tm.removeFiles(copied)
		return "", fmt.Errorf("无效的会话ID格式")
	}

	req := &TaskCreateRequest{
		ID:             generateEventID(),
		SessionID:      newSessionID,
		Username:       source.Username,
		Task:           source.TaskType,
		Timestamp:      time.Now().Unix(),
		Content:        content,
		Params:         srcParams,
		Attachments:    newAtts,
		CountryIsoCode: source.CountryIsoCode,
	}
	session := &database.Session{
		ID:              newSessionID,
		Username:        source.Username,
		Title:           tm.generateTaskTitle(req),
		TaskType:        source.TaskType,
		Content:         content,
		Params:          mustMarshalJSON(srcParams),
		Attachments:     mustMarshalJSON(newAtts),
		Status:          TaskStatusTodo,
		AssignedAgent:   "",
		CountryIsoCode:  source.CountryIsoCode,
		Share:           source.Share,
		ParentSessionID: sourceID,
		RescanKind:      "normal",
	}
	// Serialize the duplicate check and creation so two concurrent requests
	// cannot both pass the check before either child row exists.
	tm.derivedMu.Lock()
	active, err := tm.taskStore.HasActiveChild(sourceID, "normal")
	if err != nil {
		tm.derivedMu.Unlock()
		tm.removeFiles(copied)
		return "", fmt.Errorf("检查派生任务状态失败: %v", err)
	}
	if active {
		tm.derivedMu.Unlock()
		tm.removeFiles(copied)
		return "", fmt.Errorf("该任务已有正在执行的重扫任务，请等待其完成")
	}
	if err := tm.taskStore.CreateSession(session); err != nil {
		tm.derivedMu.Unlock()
		tm.removeFiles(copied)
		return "", fmt.Errorf("预存任务失败: %v", err)
	}
	tm.mu.Lock()
	tm.tasks[newSessionID] = req
	tm.mu.Unlock()
	tm.derivedMu.Unlock()

	if err := tm.dispatchTask(newSessionID, traceID); err != nil {
		tm.cleanupFailedTask(newSessionID, traceID)
		tm.removeFiles(copied)
		return "", err
	}
	return newSessionID, nil
}

// ReverifyFinding re-runs the single Infra finding (target,cve) and later reports
// a tri-state conclusion on the source session.
func (tm *TaskManager) ReverifyFinding(sourceID, username, traceID string, index int, findingRef string) (string, error) {
	source, err := tm.taskStore.GetSession(sourceID)
	if err != nil {
		return "", fmt.Errorf("任务不存在")
	}
	if source.Username != username {
		return "", fmt.Errorf("无权限")
	}
	if source.TaskType != agent.TaskTypeAIInfraScan {
		return "", fmt.Errorf("本期仅支持 AI-Infra-Scan 复验")
	}
	if source.RescanKind == "reverify" {
		return "", fmt.Errorf("派生复验任务不支持再次复验")
	}
	if !isTerminalTaskStatus(source.Status) {
		return "", fmt.Errorf("任务进行中，无法复验")
	}

	resultMsg, err := tm.taskStore.GetLatestSessionEventByType(sourceID, "resultUpdate")
	if err != nil {
		return "", fmt.Errorf("任务结果不存在")
	}
	target, cve, component, err := findingAt(resultMsg.EventData, index)
	if err != nil {
		return "", err
	}
	if findingRef != "" && findingRef != fmt.Sprintf("infra|target=%s|cve=%s", target, cve) {
		return "", fmt.Errorf("findingRef 不匹配")
	}
	if target == "" || cve == "" {
		return "", fmt.Errorf("该 finding 缺少目标或 CVE，无法复验")
	}
	// A deterministic re-run resolves CVEs against the current rule set. If the
	// rule is gone (renamed/removed/updated), an absent CVE would be a false
	// "fixed"; refuse up front instead of queueing a scan that cannot prove it.
	if !tm.cveRuleKnown(cve, source.CountryIsoCode) {
		return "", fmt.Errorf("当前漏洞规则库中不存在 %s，无法复验（规则可能已更新）", cve)
	}

	var srcParams map[string]interface{}
	if len(source.Params) > 0 {
		_ = json.Unmarshal(source.Params, &srcParams)
	}
	// If the source used model analysis its findings may include AI-derived ones a
	// deterministic re-run cannot reproduce; remember that so "absent" becomes
	// "error" (can't confirm fixed) rather than a false "fixed".
	usedAI := false
	for _, k := range []string{"model", "model_id", "eval_model", "eval_model_id"} {
		if _, ok := srcParams[k]; ok {
			usedAI = true
			break
		}
	}
	dparams := map[string]interface{}{
		"reverify_source":    sourceID,
		"reverify_target":    target,
		"reverify_cve":       cve,
		"reverify_component": component,
		"reverify_used_ai":   usedAI,
	}
	// Keep only non-model scan options; dropping any model key disables the AI leg
	// so the re-run is deterministic.
	for _, k := range []string{"headers", "timeout"} {
		if v, ok := srcParams[k]; ok {
			dparams[k] = v
		}
	}

	newID := uuid.NewString()
	req := &TaskCreateRequest{
		ID:             generateEventID(),
		SessionID:      newID,
		Username:       source.Username,
		Task:           agent.TaskTypeAIInfraScan,
		Timestamp:      time.Now().Unix(),
		Content:        target,
		Params:         dparams,
		CountryIsoCode: source.CountryIsoCode,
	}
	session := &database.Session{
		ID:              newID,
		Username:        source.Username,
		Title:           "复验: " + cve + " " + target,
		TaskType:        agent.TaskTypeAIInfraScan,
		Content:         target,
		Params:          mustMarshalJSON(dparams),
		Attachments:     mustMarshalJSON([]string{}),
		Status:          TaskStatusTodo,
		CountryIsoCode:  source.CountryIsoCode,
		Share:           false,
		ParentSessionID: sourceID,
		RescanKind:      "reverify",
	}
	// Serialize the duplicate check and creation, same as rescan: a double click
	// must not launch the same (target, cve) scan twice and write two conflicting
	// conclusions.
	tm.derivedMu.Lock()
	active, err := tm.taskStore.HasActiveReverifyChild(sourceID, target, cve)
	if err != nil {
		tm.derivedMu.Unlock()
		return "", fmt.Errorf("检查复验任务状态失败: %v", err)
	}
	if active {
		tm.derivedMu.Unlock()
		return "", fmt.Errorf("该 finding 已有正在执行的复验任务，请等待其完成")
	}
	if err := tm.taskStore.CreateSession(session); err != nil {
		tm.derivedMu.Unlock()
		return "", fmt.Errorf("创建复验任务失败: %v", err)
	}
	tm.mu.Lock()
	tm.tasks[newID] = req
	tm.mu.Unlock()
	tm.derivedMu.Unlock()
	if err := tm.dispatchTask(newID, traceID); err != nil {
		// Conclude before cleanup: the claim deletes the derived row, so the
		// conclusion has to be written while it still exists.
		tm.concludeReverify(newID, "error", "复验任务下发失败", false)
		tm.cleanupTask(newID)
		return "", err
	}
	return newID, nil
}

// FailOrphanedReverifies writes an error conclusion for re-verify derived tasks
// left unfinished by a restart, then removes them.
func (tm *TaskManager) FailOrphanedReverifies() {
	children, err := tm.taskStore.GetReverifyChildren()
	if err != nil {
		log.Errorf("扫描遗留复验任务失败: %v", err)
		return
	}
	for _, s := range children {
		tm.finalizeOrphanReverify(s, "服务重启或中断，复验未完成")
	}
}

// finalizeOrphanReverify removes a leftover re-verify row, writing an error
// conclusion unless one was already written for it (a stale done/terminated row
// from a cleanup that failed after the conclusion committed).
func (tm *TaskManager) finalizeOrphanReverify(s *database.Session, reason string) {
	if s.ParentSessionID != "" {
		if exists, err := tm.taskStore.HasReverifyConclusion(s.ParentSessionID, s.ID); err == nil && exists {
			tm.cleanupTask(s.ID)
			_ = tm.taskStore.DeleteSessionWithMessages(s.ID)
			return
		}
	}
	if !tm.concludeReverify(s.ID, "error", reason, false) {
		log.Warnf("遗留复验任务暂未收尾，等待下次重试: sessionId=%s", s.ID)
	}
}

// FailReverifiesForAgent concludes re-verify derived tasks assigned to an agent
// that just disconnected, so the source does not wait forever.
func (tm *TaskManager) FailReverifiesForAgent(agentID string) {
	if agentID == "" {
		return
	}
	children, err := tm.taskStore.GetReverifyChildren()
	if err != nil {
		log.Errorf("扫描遗留复验任务失败: %v", err)
		return
	}
	for _, s := range children {
		if s.AssignedAgent != agentID {
			continue
		}
		tm.finalizeOrphanReverify(s, "Agent 断开，复验未完成")
	}
}

func (tm *TaskManager) HandleAgentEvent(sessionId string, eventType string, event interface{}) {
	log.Debugf("收到Agent事件: sessionId=%s, eventType=%s", sessionId, eventType)

	if tm.shouldIgnoreAgentEvent(sessionId, eventType) {
		log.Infof("忽略无效或终态任务的Agent事件: sessionId=%s, eventType=%s", sessionId, eventType)
		return
	}

	// 使用通用事件处理函数
	tm.handleEvent(sessionId, eventType, event)

	// 根据事件类型记录特定日志
	switch eventType {
	case "liveStatus":
		if convertedEvent, err := convertToStruct(event, &LiveStatusEvent{}); err == nil {
			if liveStatusEvent, ok := convertedEvent.(*LiveStatusEvent); ok {
				log.Debugf("liveStatus事件详情: sessionId=%s, text=%s", sessionId, liveStatusEvent.Text)
			}
		}
	case "planUpdate":
		if convertedEvent, err := convertToStruct(event, &PlanUpdateEvent{}); err == nil {
			if planUpdateEvent, ok := convertedEvent.(*PlanUpdateEvent); ok {
				log.Infof("收到计划更新: sessionId=%s, tasks=%d", sessionId, len(planUpdateEvent.Tasks))
			}
		}
	case "newPlanStep":
		if convertedEvent, err := convertToStruct(event, &NewPlanStepEvent{}); err == nil {
			if newPlanStepEvent, ok := convertedEvent.(*NewPlanStepEvent); ok {
				log.Infof("新计划步骤: sessionId=%s, stepId=%s", sessionId, newPlanStepEvent.StepID)
			}
		}
	case "statusUpdate":
		if convertedEvent, err := convertToStruct(event, &StatusUpdateEvent{}); err == nil {
			if statusUpdateEvent, ok := convertedEvent.(*StatusUpdateEvent); ok {
				log.Infof("状态更新: sessionId=%s, status=%s", sessionId, statusUpdateEvent.AgentStatus)
			}
		}
	case "toolUsed":
		if convertedEvent, err := convertToStruct(event, &ToolUsedEvent{}); err == nil {
			if toolUsedEvent, ok := convertedEvent.(*ToolUsedEvent); ok {
				log.Infof("工具使用: sessionId=%s, tools=%d", sessionId, len(toolUsedEvent.Tools))
			}
		}
	case "actionLog":
		if convertedEvent, err := convertToStruct(event, &ActionLogEvent{}); err == nil {
			if actionLogEvent, ok := convertedEvent.(*ActionLogEvent); ok {
				log.Debugf("动作日志: sessionId=%s, actionId=%s", sessionId, actionLogEvent.ActionID)
			}
		}
	case "error":
		log.Errorf("错误事件: sessionId=%s %v", sessionId, event)
		if tm.maybeFinishReverify(sessionId, "error", event) {
			break
		}
		err := tm.taskStore.UpdateSessionStatus(sessionId, TaskStatusError)
		if err != nil {
			log.Errorf("更新任务失败: sessionId=%s, error=%v", sessionId, err)
		}
		// 任务已进入终态；停止心跳并释放 SSE，否则前端会一直收到
		// “思考中...”并停留在旧状态。
		go tm.cleanupTask(sessionId)
	case "resultUpdate":
		if convertedEvent, err := convertToStruct(event, &ResultUpdateEvent{}); err == nil {
			if _, ok := convertedEvent.(*ResultUpdateEvent); ok {
				log.Infof("任务完成: sessionId=%s", sessionId)
				if tm.maybeFinishReverify(sessionId, "resultUpdate", event) {
					break
				}

				// 监控相关代码已移除

				// 更新任务状态为已完成
				err := tm.taskStore.UpdateSessionStatus(sessionId, TaskStatusDone)
				if err != nil {
					log.Errorf("更新任务状态为已完成失败: sessionId=%s, error=%v", sessionId, err)
				} else {
					log.Infof("任务状态已更新为已完成: sessionId=%s", sessionId)
				}
				// 任务完成，可以清理资源
				go tm.cleanupTask(sessionId)
			}
		}
	default:
		log.Debugf("未知事件类型: sessionId=%s, eventType=%s", sessionId, eventType)
	}
}

// convertToStruct 将 interface{} 转换为指定的结构体类型
func convertToStruct(data interface{}, target interface{}) (interface{}, error) {
	// 先序列化为JSON
	jsonData, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}

	// 再反序列化为目标结构体
	err = json.Unmarshal(jsonData, target)
	if err != nil {
		return nil, err
	}

	return target, nil
}

// generateSecureFileName 生成安全的唯一文件名
func generateSecureFileName(originalName string) string {
	// 获取文件扩展名
	ext := filepath.Ext(originalName)

	// 获取不带扩展名的原始文件名
	baseName := strings.TrimSuffix(originalName, ext)

	// 生成UUID
	uuid := generateUUID()

	// 组合：UUID_原始文件名.扩展名
	return fmt.Sprintf("%s_%s%s", baseName, uuid, ext)
}

// generateUUID 生成简单的UUID
func generateUUID() string {
	return fmt.Sprintf("%d_%d", time.Now().UnixNano(), time.Now().Unix())
}

// 通用事件处理函数
func (tm *TaskManager) handleEvent(sessionId string, eventType string, event interface{}) {
	log.Debugf("开始处理事件: sessionId=%s, eventType=%s", sessionId, eventType)

	// 生成事件ID
	id := generateEventID()

	// 获取事件的时间戳
	timestamp := getEventTimestamp(event)

	// 存储事件到数据库
	err := tm.taskStore.StoreEvent(id, sessionId, eventType, event, timestamp)
	if err != nil {
		log.Errorf("存储事件失败: sessionId=%s, eventType=%s, error=%v", sessionId, eventType, err)
		return
	}

	// 推送事件到SSE
	err = tm.sseManager.SendEvent(id, sessionId, eventType, event)
	if err != nil {
		// 如果是连接不存在的错误，记录为调试信息而不是错误
		if strings.Contains(err.Error(), "连接不存在") {
			log.Debugf("SSE连接已关闭，跳过事件推送: sessionId=%s, eventType=%s", sessionId, eventType)
		} else {
			log.Errorf("推送事件到SSE失败: sessionId=%s, eventType=%s, error=%v", sessionId, eventType, err)
		}
		return
	}

	// 记录日志
	log.Debugf("事件处理完成: sessionId=%s, eventType=%s", sessionId, eventType)
}

// getEventTimestamp 获取事件的时间戳
func getEventTimestamp(event interface{}) int64 {
	// 使用反射获取Timestamp字段
	v := reflect.ValueOf(event)
	if v.Kind() == reflect.Ptr {
		v = v.Elem()
	}

	if v.Kind() == reflect.Struct {
		if field := v.FieldByName("Timestamp"); field.IsValid() && field.CanInterface() {
			if timestamp, ok := field.Interface().(int64); ok {
				return timestamp
			}
		}
	}

	// 如果无法获取时间戳，使用当前时间
	return time.Now().UnixMilli()
}

// TerminateTask 终止任务
func (tm *TaskManager) TerminateTask(sessionId string, username string, traceID string) error {
	log.Infof("开始终止任务: trace_id=%s, sessionId=%s, username=%s", traceID, sessionId, username)

	// 检查任务是否存在
	session, err := tm.taskStore.GetSession(sessionId)
	if err != nil {
		log.Errorf("任务不存在: trace_id=%s, sessionId=%s, username=%s", traceID, sessionId, username)
		return fmt.Errorf("任务不存在")
	}

	// 验证用户权限（只有任务创建者才能终止任务）
	if session.Username != username {
		log.Errorf("无权限终止任务: trace_id=%s, sessionId=%s, username=%s, owner=%s", traceID, sessionId, username, session.Username)
		return fmt.Errorf("无权限操作此任务")
	}

	if isTerminalTaskStatus(session.Status) {
		log.Infof("任务已结束，无需终止: trace_id=%s, sessionId=%s, status=%s", traceID, sessionId, session.Status)
		return fmt.Errorf("任务已结束，无需终止")
	}

	// 通知 Agent 终止任务
	if session.AssignedAgent != "" {
		log.Infof("通知Agent终止任务: trace_id=%s, sessionId=%s, agentId=%s", traceID, sessionId, session.AssignedAgent)
		tm.notifyAgentToTerminate(session.AssignedAgent, sessionId, traceID)
	}

	// 发送终止事件给前端
	tm.sendTerminationEvent(sessionId, traceID)

	// 更新任务状态为已终止
	err = tm.taskStore.UpdateSessionStatus(sessionId, TaskStatusTerminated)
	if err != nil {
		log.Errorf("更新任务状态失败: trace_id=%s, sessionId=%s, error=%v", traceID, sessionId, err)
		return fmt.Errorf("更新任务状态失败")
	}

	log.Infof("任务终止完成: trace_id=%s, sessionId=%s", traceID, sessionId)

	// A terminated re-verify derived task must still leave a conclusion on its source.
	if session.RescanKind == "reverify" && session.ParentSessionID != "" {
		tm.concludeReverify(sessionId, "error", "复验任务被终止", false)
	}

	// 监控相关代码已移除

	// 异步清理任务资源
	go tm.cleanupTask(sessionId)

	return nil
}

// notifyAgentToTerminate 通知 Agent 终止任务（简化版本）
func (tm *TaskManager) notifyAgentToTerminate(agentID string, sessionId string, traceID string) {
	// 获取 Agent 连接
	availableAgents := tm.agentManager.GetAvailableAgents()
	for _, agent := range availableAgents {
		agent.stateMu.RLock()
		currentAgentID := agent.agentID
		isActive := agent.isActive
		agent.stateMu.RUnlock()

		if currentAgentID == agentID && isActive {
			// 发送终止消息给 Agent
			terminateMsg := WSMessage{
				Type: "terminate",
				Content: map[string]interface{}{
					"session_id": sessionId,
					"reason":     "用户主动终止",
				},
			}

			// 直接发送，无重试机制
			err := agent.writeJSON(terminateMsg)
			if err != nil {
				log.Errorf("发送终止消息给Agent %s失败: %v", agentID, err)
			} else {
				log.Infof("终止消息已发送给Agent %s: trace_id=%s, sessionId=%s", agentID, traceID, sessionId)
			}
			return
		}
	}

	log.Warnf("未找到可终止的Agent连接: trace_id=%s, sessionId=%s, agentId=%s", traceID, sessionId, agentID)
}

// sendTerminationEvent 发送终止事件给前端
func (tm *TaskManager) sendTerminationEvent(sessionId string, traceID string) {
	event := StatusUpdateEvent{
		ID:          generateEventID(),
		Type:        "statusUpdate",
		Timestamp:   time.Now().UnixMilli(),
		AgentStatus: "terminated",
		Brief:       "任务已终止",
		Description: "用户主动终止了任务执行",
		NoRender:    false,
	}

	// 使用通用事件处理函数
	tm.handleEvent(sessionId, "statusUpdate", event)

	log.Infof("终止事件已发送: trace_id=%s, sessionId=%s", traceID, sessionId)
}

func isTerminalTaskStatus(status string) bool {
	switch status {
	case TaskStatusDone, TaskStatusError, TaskStatusTerminated:
		return true
	default:
		return false
	}
}

func (tm *TaskManager) shouldIgnoreAgentEvent(sessionId string, eventType string) bool {
	status, err := tm.taskStore.GetSessionStatus(sessionId)
	if err != nil {
		return true
	}
	return isTerminalTaskStatus(status)
}

// generateEventID 生成事件ID
func generateEventID() string {
	return time.Now().Format("20060102150405") + "_" + fmt.Sprintf("%d", time.Now().UnixNano())
}

// UpdateTask 更新任务信息
func (tm *TaskManager) UpdateTask(sessionId string, req *TaskUpdateRequest, username string, traceID string) error {
	log.Infof("开始更新任务: trace_id=%s, sessionId=%s, username=%s", traceID, sessionId, username)

	// 1. 验证任务是否存在
	session, err := tm.taskStore.GetSession(sessionId)
	if err != nil {
		log.Errorf("任务不存在: trace_id=%s, sessionId=%s, username=%s", traceID, sessionId, username)
		return fmt.Errorf("任务不存在")
	}

	// 2. 验证权限（只有任务创建者才能更新）
	if session.Username != username {
		log.Errorf("无权限操作此任务: trace_id=%s, sessionId=%s, username=%s, owner=%s", traceID, sessionId, username, session.Username)
		return fmt.Errorf("无权限操作此任务")
	}

	// 3. 更新任务信息
	updates := map[string]interface{}{
		"title": req.Title,
	}
	err = tm.taskStore.UpdateSession(sessionId, updates)
	if err != nil {
		log.Errorf("更新任务信息失败: trace_id=%s, sessionId=%s, error=%v", traceID, sessionId, err)
		return fmt.Errorf("更新任务信息失败: %v", err)
	}

	log.Infof("任务信息更新成功: trace_id=%s, sessionId=%s, username=%s", traceID, sessionId, username)
	return nil
}

// DeleteTask 删除任务
func (tm *TaskManager) DeleteTask(sessionId string, username string, traceID string) error {
	log.Infof("开始删除任务: trace_id=%s, sessionId=%s, username=%s", traceID, sessionId, username)

	// 检查任务是否存在
	session, err := tm.taskStore.GetSession(sessionId)
	if err != nil {
		log.Errorf("任务不存在: trace_id=%s, sessionId=%s, username=%s", traceID, sessionId, username)
		return fmt.Errorf("任务不存在")
	}

	// 验证用户权限：
	// 1. 任务创建者始终可以删除
	// 2. 共享任务允许 Web 公共视角（public_user / 空用户）删除，
	//    以便在前端管理通过 API 创建的共享任务
	isSharedWebDelete := session.Share && (username == "" || username == PublicUser)
	if session.Username != username && !isSharedWebDelete {
		log.Errorf("无权限操作此任务: trace_id=%s, sessionId=%s, username=%s, owner=%s", traceID, sessionId, username, session.Username)
		return fmt.Errorf("无权限操作此任务")
	}

	if session.Status == TaskStatusDoing {
		log.Infof("删除运行中任务前先终止执行: trace_id=%s, sessionId=%s, agentId=%s", traceID, sessionId, session.AssignedAgent)
		if session.AssignedAgent != "" {
			tm.notifyAgentToTerminate(session.AssignedAgent, sessionId, traceID)
		}
		if err := tm.taskStore.UpdateSessionStatus(sessionId, TaskStatusTerminated); err != nil {
			log.Errorf("删除前标记任务终止失败: trace_id=%s, sessionId=%s, error=%v", traceID, sessionId, err)
			return fmt.Errorf("删除前终止任务失败: %v", err)
		}
		tm.sendTerminationEvent(sessionId, traceID)
	}

	// 使用事务删除会话及其所有消息
	err = tm.taskStore.DeleteSessionWithMessages(sessionId)
	if err != nil {
		log.Errorf("删除任务失败: trace_id=%s, sessionId=%s, error=%v", traceID, sessionId, err)
		return fmt.Errorf("删除任务失败: %v", err)
	}

	// 删除附件文件
	err = tm.deleteSessionAttachments(session)
	if err != nil {
		log.Errorf("删除附件文件失败: trace_id=%s, sessionId=%s, error=%v", traceID, sessionId, err)
		// 附件删除失败不影响主流程，只记录警告
	}

	// 清理内存中的任务数据
	tm.mu.Lock()
	delete(tm.tasks, sessionId)
	tm.mu.Unlock()

	// 关闭SSE连接
	tm.CloseSSESession(sessionId)

	log.Infof("任务删除完成: trace_id=%s, sessionId=%s", traceID, sessionId)
	return nil
}

// deleteSessionAttachments 删除会话的附件文件
func (tm *TaskManager) deleteSessionAttachments(session *database.Session) error {
	if session.Attachments == nil {
		return nil
	}

	var attachmentURLs []string
	if err := json.Unmarshal(session.Attachments, &attachmentURLs); err != nil {
		return fmt.Errorf("解析附件URL失败: %v", err)
	}

	for _, url := range attachmentURLs {
		// 从URL中提取文件名
		fileName := tm.extractFileNameFromURL(url)
		if fileName == url {
			// 如果无法提取文件名，跳过
			continue
		}

		// 构建完整的文件路径
		filePath := filepath.Join(tm.fileConfig.UploadDir, fileName)

		// 删除文件
		if err := os.Remove(filePath); err != nil {
			if !os.IsNotExist(err) {
				log.Errorf("删除附件文件失败: %s, error: %v", filePath, err)
			}
		} else {
			log.Debugf("删除附件文件成功: %s", filePath)
		}
	}

	return nil
}

// UploadFileResult 文件上传结果
type UploadFileResult struct {
	Filename string `json:"filename"` // 原始文件名
	FileURL  string `json:"fileUrl"`  // 文件访问URL
}

// UploadFile 上传文件
func (tm *TaskManager) UploadFile(file *multipart.FileHeader, traceID string) (*UploadFileResult, error) {
	log.Infof("开始文件上传: trace_id=%s, originalName=%s, size=%d", traceID, file.Filename, file.Size)

	// 保存原始文件名
	originalName := file.Filename

	// 生成安全的唯一文件名
	fileName := generateSecureFileName(file.Filename)
	log.Debugf("生成安全文件名: trace_id=%s, originalName=%s, secureName=%s", traceID, originalName, fileName)

	// 使用配置的上传目录
	uploadDir := tm.fileConfig.UploadDir
	if err := os.MkdirAll(uploadDir, 0755); err != nil {
		log.Errorf("创建上传目录失败: trace_id=%s, path=%s, error=%v", traceID, uploadDir, err)
		return nil, fmt.Errorf("创建上传目录失败: %v", err)
	}

	// 创建文件路径
	filePath := filepath.Join(uploadDir, fileName)

	// 保存文件到本地
	src, err := file.Open()
	if err != nil {
		log.Errorf("打开上传文件失败: trace_id=%s, originalName=%s, error=%v", traceID, originalName, err)
		return nil, fmt.Errorf("打开文件失败: %v", err)
	}
	defer src.Close()

	dst, err := os.Create(filePath)
	if err != nil {
		log.Errorf("创建目标文件失败: trace_id=%s, filePath=%s, error=%v", traceID, filePath, err)
		return nil, fmt.Errorf("创建文件失败: %v", err)
	}
	defer dst.Close()

	// 复制文件内容并验证
	written, err := io.Copy(dst, src)
	if err != nil {
		// 清理已创建的文件
		os.Remove(filePath)
		log.Errorf("文件写入失败: trace_id=%s, filePath=%s, error=%v", traceID, filePath, err)
		return nil, fmt.Errorf("保存文件失败: %v", err)
	}

	// 验证写入的文件大小
	if written != file.Size {
		os.Remove(filePath)
		log.Errorf("文件写入不完整: trace_id=%s, expected=%d, actual=%d, filePath=%s", traceID, file.Size, written, filePath)
		return nil, fmt.Errorf("文件写入不完整")
	}

	// 生成文件访问URL
	fileURL := tm.fileConfig.GetFileURL(fileName)

	log.Infof("文件上传成功: trace_id=%s, originalName=%s, secureName=%s, size=%d, fileURL=%s", traceID, originalName, fileName, written, fileURL)

	return &UploadFileResult{
		Filename: originalName,
		FileURL:  fileURL,
	}, nil
}

// ChunkUploadResult 分片上传结果
type ChunkUploadResult struct {
	ChunkIndex  int    `json:"chunkIndex"`  // 当前分片索引
	TotalChunks int    `json:"totalChunks"` // 总分片数
	Message     string `json:"message"`     // 消息
}

// MergeChunksResult 合并分片结果
type MergeChunksResult struct {
	Filename string `json:"filename"` // 原始文件名
	FileURL  string `json:"fileUrl"`  // 文件访问URL
	FileSize int64  `json:"fileSize"` // 文件大小
}

// validatePathSafety 验证路径安全性，确保路径在基础目录内
func (tm *TaskManager) validatePathSafety(targetPath string) error {
	// 获取基础目录的绝对路径
	baseDir, err := filepath.Abs(tm.fileConfig.UploadDir)
	if err != nil {
		return fmt.Errorf("获取基础目录失败: %v", err)
	}

	// 获取目标路径的绝对路径
	absPath, err := filepath.Abs(targetPath)
	if err != nil {
		return fmt.Errorf("获取目标路径失败: %v", err)
	}

	// 清理路径（处理 .. 等）
	cleanPath := filepath.Clean(absPath)

	// 验证目标路径是否在基础目录内
	if !strings.HasPrefix(cleanPath, baseDir+string(filepath.Separator)) && cleanPath != baseDir {
		return fmt.Errorf("路径越界: %s 不在 %s 内", cleanPath, baseDir)
	}

	return nil
}

// UploadFileChunk 上传文件分片
func (tm *TaskManager) UploadFileChunk(fileID string, filename string, chunkIndex int, totalChunks int, chunkData []byte, traceID string) (*ChunkUploadResult, error) {
	log.Infof("开始分片上传: trace_id=%s, fileID=%s, filename=%s, chunkIndex=%d/%d, size=%d",
		traceID, fileID, filename, chunkIndex+1, totalChunks, len(chunkData))

	// 创建临时目录存储分片
	tempDir := filepath.Join(tm.fileConfig.UploadDir, "temp", fileID)

	// 验证路径安全性（防止路径穿越）
	if err := tm.validatePathSafety(tempDir); err != nil {
		log.Errorf("路径安全校验失败: trace_id=%s, path=%s, error=%v", traceID, tempDir, err)
		return nil, fmt.Errorf("无效的文件路径")
	}

	if err := os.MkdirAll(tempDir, 0755); err != nil {
		log.Errorf("创建临时目录失败: trace_id=%s, path=%s, error=%v", traceID, tempDir, err)
		return nil, fmt.Errorf("创建临时目录失败: %v", err)
	}

	// 保存分片到临时目录
	chunkPath := filepath.Join(tempDir, fmt.Sprintf("chunk_%d", chunkIndex))

	// 验证分片路径安全性
	if err := tm.validatePathSafety(chunkPath); err != nil {
		log.Errorf("分片路径安全校验失败: trace_id=%s, path=%s, error=%v", traceID, chunkPath, err)
		return nil, fmt.Errorf("无效的文件路径")
	}

	if err := os.WriteFile(chunkPath, chunkData, 0644); err != nil {
		log.Errorf("保存分片失败: trace_id=%s, chunkPath=%s, error=%v", traceID, chunkPath, err)
		return nil, fmt.Errorf("保存分片失败: %v", err)
	}

	log.Infof("分片上传成功: trace_id=%s, fileID=%s, chunkIndex=%d/%d", traceID, fileID, chunkIndex+1, totalChunks)

	return &ChunkUploadResult{
		ChunkIndex:  chunkIndex,
		TotalChunks: totalChunks,
		Message:     fmt.Sprintf("分片 %d/%d 上传成功", chunkIndex+1, totalChunks),
	}, nil
}

// MergeFileChunks 合并文件分片
func (tm *TaskManager) MergeFileChunks(fileID string, filename string, totalChunks int, fileSize int64, traceID string) (*MergeChunksResult, error) {
	log.Infof("开始合并分片: trace_id=%s, fileID=%s, filename=%s, totalChunks=%d, expectedSize=%d",
		traceID, fileID, filename, totalChunks, fileSize)

	tempDir := filepath.Join(tm.fileConfig.UploadDir, "temp", fileID)

	// 验证临时目录路径安全性（防止路径穿越）
	if err := tm.validatePathSafety(tempDir); err != nil {
		log.Errorf("临时目录路径安全校验失败: trace_id=%s, path=%s, error=%v", traceID, tempDir, err)
		return nil, fmt.Errorf("无效的文件路径")
	}

	// 确保最终完成后清理临时目录
	defer func() {
		if err := os.RemoveAll(tempDir); err != nil {
			log.Warnf("清理临时文件失败: trace_id=%s, path=%s, error=%v", traceID, tempDir, err)
		}
	}()

	// 读取并合并所有分片
	var mergedData []byte
	for i := 0; i < totalChunks; i++ {
		chunkPath := filepath.Join(tempDir, fmt.Sprintf("chunk_%d", i))

		// 验证分片路径安全性
		if err := tm.validatePathSafety(chunkPath); err != nil {
			log.Errorf("分片路径安全校验失败: trace_id=%s, path=%s, error=%v", traceID, chunkPath, err)
			return nil, fmt.Errorf("无效的文件路径")
		}

		chunkData, err := os.ReadFile(chunkPath)
		if err != nil {
			log.Errorf("读取分片失败: trace_id=%s, chunkPath=%s, error=%v", traceID, chunkPath, err)
			return nil, fmt.Errorf("读取分片 %d 失败: %v", i, err)
		}
		mergedData = append(mergedData, chunkData...)
	}

	// 验证文件大小
	if int64(len(mergedData)) != fileSize {
		log.Errorf("文件大小不匹配: trace_id=%s, expected=%d, actual=%d", traceID, fileSize, len(mergedData))
		return nil, fmt.Errorf("文件大小不匹配: 期望 %d 字节, 实际 %d 字节", fileSize, len(mergedData))
	}

	// 生成安全的唯一文件名
	secureFileName := generateSecureFileName(filename)

	// 保存合并后的文件
	uploadDir := tm.fileConfig.UploadDir
	if err := os.MkdirAll(uploadDir, 0755); err != nil {
		log.Errorf("创建上传目录失败: trace_id=%s, path=%s, error=%v", traceID, uploadDir, err)
		return nil, fmt.Errorf("创建上传目录失败: %v", err)
	}

	filePath := filepath.Join(uploadDir, secureFileName)

	// 验证最终文件路径安全性
	if err := tm.validatePathSafety(filePath); err != nil {
		log.Errorf("文件路径安全校验失败: trace_id=%s, path=%s, error=%v", traceID, filePath, err)
		return nil, fmt.Errorf("无效的文件路径")
	}

	if err := os.WriteFile(filePath, mergedData, 0644); err != nil {
		log.Errorf("保存合并文件失败: trace_id=%s, filePath=%s, error=%v", traceID, filePath, err)
		return nil, fmt.Errorf("保存文件失败: %v", err)
	}

	// 生成文件访问URL
	fileURL := tm.fileConfig.GetFileURL(secureFileName)

	log.Infof("文件合并成功: trace_id=%s, fileID=%s, filename=%s, secureName=%s, size=%d, fileURL=%s",
		traceID, fileID, filename, secureFileName, len(mergedData), fileURL)

	return &MergeChunksResult{
		Filename: filename,
		FileURL:  fileURL,
		FileSize: int64(len(mergedData)),
	}, nil
}

// GetUserTasks 获取指定用户的任务列表，只返回属于该用户的会话，确保用户只能看到自己的任务。
func (tm *TaskManager) GetUserTasks(username string, traceID string) ([]map[string]interface{}, error) {
	// 从数据库获取用户的任务列表
	sessions, err := tm.taskStore.GetUserSessions(username)
	if err != nil {
		log.Errorf("获取用户任务列表失败: trace_id=%s, username=%s, error=%v", traceID, username, err)
		return nil, fmt.Errorf("获取任务列表失败: %v", err)
	}

	// 转换为前端需要的格式
	var tasks []map[string]interface{}
	for _, session := range sessions {
		task := buildTaskSummary(session)

		// 添加完成时间（如果任务已完成）
		if session.CompletedAt != nil {
			task["completedAt"] = *session.CompletedAt
		} else {
			task["completedAt"] = nil
		}

		tasks = append(tasks, task)
	}
	return tasks, nil
}

// GetUserTasksByType 获取指定用户的任务列表，支持可选的任务类型过滤
func (tm *TaskManager) GetUserTasksByType(username string, taskType string, traceID string) ([]map[string]interface{}, error) {
	// 从数据库获取用户的任务列表（支持类型过滤）
	sessions, err := tm.taskStore.GetUserSessionsByType(username, taskType)
	if err != nil {
		log.Errorf("获取用户任务列表失败: trace_id=%s, username=%s, taskType=%s, error=%v", traceID, username, taskType, err)
		return nil, fmt.Errorf("获取任务列表失败: %v", err)
	}

	// 转换为前端需要的格式
	var tasks []map[string]interface{}
	for _, session := range sessions {
		task := buildTaskSummary(session)

		// 添加完成时间（如果任务已完成）
		if session.CompletedAt != nil {
			task["completedAt"] = *session.CompletedAt
		} else {
			task["completedAt"] = nil
		}

		tasks = append(tasks, task)
	}
	return tasks, nil
}

// SearchUserTasksSimple 使用简化参数搜索指定用户的任务，支持单个查询关键词和分页
func (tm *TaskManager) SearchUserTasksSimple(username string, searchParams database.SimpleSearchParams, traceID string) ([]map[string]interface{}, error) {
	log.Infof("开始简化搜索用户任务: trace_id=%s, username=%s, query=%s, taskType=%s", traceID, username, searchParams.Query, searchParams.TaskType)

	// 验证和设置默认分页参数
	if searchParams.Page < 1 {
		searchParams.Page = 1
	}
	if searchParams.PageSize < 1 {
		searchParams.PageSize = 10
	}
	if searchParams.PageSize > 100 {
		searchParams.PageSize = 100 // 限制最大页面大小
	}

	// 从数据库搜索用户的任务列表
	sessions, _, err := tm.taskStore.SearchUserSessionsSimple(username, searchParams)
	if err != nil {
		log.Errorf("简化搜索用户任务失败: trace_id=%s, username=%s, taskType=%s, error=%v", traceID, username, searchParams.TaskType, err)
		return nil, fmt.Errorf("搜索任务失败: %v", err)
	}

	// 转换为前端需要的格式
	var tasks []map[string]interface{}
	for _, session := range sessions {
		task := buildTaskSummary(session)

		// 添加完成时间（如果任务已完成）
		if session.CompletedAt != nil {
			task["completedAt"] = *session.CompletedAt
		} else {
			task["completedAt"] = nil
		}

		tasks = append(tasks, task)
	}
	return tasks, nil
}

func buildTaskSummary(session *database.Session) map[string]interface{} {
	source, sourceLabel := resolveTaskSource(session)
	return map[string]interface{}{
		"sessionId":      session.ID,
		"title":          decorateTaskTitle(session.Title, sourceLabel),
		"rawTitle":       session.Title,
		"taskType":       session.TaskType,
		"status":         session.Status,
		"countryIsoCode": session.CountryIsoCode,
		"updatedAt":      session.UpdatedAt,
		"createdAt":      session.CreatedAt,
		"source":         source,
		"sourceLabel":    sourceLabel,
	}
}

func decorateTaskTitle(title, sourceLabel string) string {
	if sourceLabel == "" {
		return title
	}
	return fmt.Sprintf("[%s] %s", sourceLabel, title)
}

func resolveTaskSource(session *database.Session) (string, string) {
	switch session.Username {
	case "", PublicUser, "demo-test":
		return "web", ""
	default:
		return "api", "API"
	}
}

// generateTaskTitle 生成任务标题（用于任务创建API）
func (tm *TaskManager) generateTaskTitle(req *TaskCreateRequest) string {
	ret := ""
	var ModelName = ""
	language := req.CountryIsoCode
	if language == "" {
		language = "zh"
	}

	// 定义语言相关的文本
	var texts struct {
		// 任务类型标题
		aiInfraScan, mcpScan, skillScan, modelJailbreak, modelRedteamReport, agentScan, otherTask string
		// 其他文本
		model, prompt, github, sse string
	}

	if language == "en" {
		texts.aiInfraScan = "AI Infra Scan - "
		texts.mcpScan = "MCP Scan - "
		texts.skillScan = "Skill Scan - "
		texts.modelJailbreak = "LLM Jailbreaking - "
		texts.modelRedteamReport = "Jailbreak Evaluation - "
		texts.agentScan = "Agent Scan - "
		texts.otherTask = "Other Task - "
		texts.model = "Model:"
		texts.prompt = "Prompt:"
		texts.github = "Github:"
		texts.sse = "SSE:"
	} else {
		texts.aiInfraScan = "AI基础设施扫描 - "
		texts.mcpScan = "MCP扫描 - "
		texts.skillScan = "Skill扫描 - "
		texts.modelJailbreak = "一键越狱任务 - "
		texts.modelRedteamReport = "大模型安全体检 - "
		texts.agentScan = "Agent安全扫描 - "
		texts.otherTask = "其他任务 - "
		texts.model = "模型:"
		texts.prompt = "prompt:"
		texts.github = "Github:"
		texts.sse = "SSE:"
	}
	if modelID, exists := req.Params["model_id"]; exists {
		switch v := modelID.(type) {
		case string:
			model, err := tm.modelStore.GetModel(v)
			if err == nil {
				ModelName = model.ModelName
			}
		case []interface{}:
			modelStr := make([]string, 0)
			for _, mid := range v {
				mid, ok := mid.(string)
				if !ok {
					continue
				}
				model, err := tm.modelStore.GetModel(mid)
				if err == nil {
					modelStr = append(modelStr, model.ModelName)
				}
			}
			ModelName = strings.Join(modelStr, ",")
		}
	}
	// 1. AI基础 ip/域名 ，文件形式：取第一行等xx个
	// 2. MCP：文件名以文件展示，github取项目名，sse取链接
	// 3. 评测：模型名 eg：qwen3模型评测任务
	// 4. 一键越狱：模型名+prompt
	switch req.Task {
	case agent.TaskTypeAIInfraScan:
		ret = texts.aiInfraScan
		if len(req.Attachments) > 0 && req.Attachments[0] != "" {
			ret += tm.extractFileNameFromURL(req.Attachments[0])
		}
		if req.Content != "" {
			ret += req.Content
		}
	case agent.TaskTypeMcpScan:
		ret = texts.mcpScan
		if len(req.Attachments) > 0 && req.Attachments[0] != "" {
			// 直接调用现有的extractFileNameFromURL方法
			ret += tm.extractFileNameFromURL(req.Attachments[0])
		} else if strings.Contains(req.Content, "github.com") {
			ret += texts.github + tm.extractFileNameFromURL(req.Content)
		} else {
			ret += texts.sse + req.Content
		}
	case agent.TaskTypeModelJailbreak:
		ret = texts.modelJailbreak + fmt.Sprintf("%s%s, %s%s", texts.model, ModelName, texts.prompt, req.Content)
	case agent.TaskTypeModelRedteamReport:
		ret = texts.modelRedteamReport + ModelName
	case agent.TaskTypeAgentScan:
		agentId, ok := req.Params["agent_id"]
		ret = texts.agentScan
		if ok {
			ret += agentId.(string)
		}
		if req.Content != "" {
			ret += " " + req.Content
		}
	case agent.TaskTypeSkillScan:
		ret = texts.skillScan
		if len(req.Attachments) > 0 && req.Attachments[0] != "" {
			ret += tm.extractFileNameFromURL(req.Attachments[0])
		} else if strings.Contains(req.Content, "github.com") {
			ret += texts.github + tm.extractFileNameFromURL(req.Content)
		} else {
			ret += req.Content
		}
	default:
		ret = texts.otherTask + req.Content
	}
	// 如果content为空，尝试从附件中提取第一个URL的文件名作为title
	return ret
}

// 辅助函数：将interface{}转换为datatypes.JSON
func mustMarshalJSON(v interface{}) datatypes.JSON {
	if v == nil {
		return datatypes.JSON("{}")
	}
	data, err := json.Marshal(v)
	if err != nil {
		return datatypes.JSON("{}")
	}
	return datatypes.JSON(data)
}

// EstablishSSEConnection 建立SSE连接
func (tm *TaskManager) EstablishSSEConnection(w http.ResponseWriter, sessionId string, username string, traceID string) error {
	log.Infof("建立SSE连接: trace_id=%s, sessionId=%s, username=%s", traceID, sessionId, username)
	err := tm.sseManager.AddConnection(sessionId, username, w)
	if err != nil {
		log.Errorf("建立SSE连接失败: trace_id=%s, sessionId=%s, username=%s, error=%v", traceID, sessionId, username, err)
	} else {
		log.Infof("SSE连接建立成功: trace_id=%s, sessionId=%s, username=%s", traceID, sessionId, username)
	}
	return err
}

// CloseSSESession 关闭SSE会话
func (tm *TaskManager) CloseSSESession(sessionId string) {
	log.Infof("关闭SSE会话: sessionId=%s", sessionId)
	tm.sseManager.RemoveConnection(sessionId)
	log.Infof("SSE会话已关闭: sessionId=%s", sessionId)
}

// 任务完成/中断时的清理
func (tm *TaskManager) cleanupTask(sessionId string) {
	log.Infof("开始清理任务资源: sessionId=%s", sessionId)

	// 清理内存中的任务数据
	tm.mu.Lock()
	delete(tm.tasks, sessionId)
	tm.mu.Unlock()

	// 注意：SSE连接已在resultUpdate事件处理中立即清理
	tm.CloseSSESession(sessionId)

	log.Infof("任务清理完成: sessionId=%s", sessionId)
}

// GetTaskDetail 获取任务详情
func (tm *TaskManager) GetTaskDetail(sessionId string, username string, traceID string) (map[string]interface{}, error) {
	log.Infof("开始获取任务详情: trace_id=%s, sessionId=%s, username=%s", traceID, sessionId, username)

	// 检查任务是否存在
	session, err := tm.taskStore.GetSession(sessionId)
	if err != nil {
		log.Errorf("获取任务详情失败: trace_id=%s, sessionId=%s, username=%s, error=%v", traceID, sessionId, username, err)
		return nil, fmt.Errorf("任务不存在")
	}

	// 验证用户权限（只有任务创建者才能查看）
	if !session.Share && session.Username != username {
		log.Errorf("无权限访问任务详情: trace_id=%s, sessionId=%s, username=%s, owner=%s", traceID, sessionId, username, session.Username)
		return nil, fmt.Errorf("无权限查看此任务")
	}

	// 获取任务的所有消息
	messages, err := tm.taskStore.GetSessionMessages(sessionId)
	if err != nil {
		log.Errorf("获取任务消息失败: trace_id=%s, sessionId=%s, error=%v", traceID, sessionId, err)
		return nil, fmt.Errorf("获取任务消息失败: %v", err)
	}

	// 处理附件信息
	var attachments []map[string]interface{}
	if session.Attachments != nil {
		var attachmentURLs []string
		if err := json.Unmarshal(session.Attachments, &attachmentURLs); err == nil {
			for _, url := range attachmentURLs {
				// 从URL中提取文件名
				fileName := tm.extractFileNameFromURL(url)
				attachments = append(attachments, map[string]interface{}{
					"filename": fileName,
					"fileUrl":  url,
				})
			}
		}
	}

	// 处理消息列表
	var messageList []map[string]interface{}
	for _, msg := range messages {
		// 解析事件数据
		var eventData map[string]interface{}
		if err := json.Unmarshal(msg.EventData, &eventData); err != nil {
			continue
		}

		messageList = append(messageList, map[string]interface{}{
			"id":        msg.ID,
			"type":      msg.Type,
			"timestamp": msg.Timestamp,
			"event":     eventData,
		})
	}

	// 处理任务参数
	var params map[string]interface{}
	if session.Params != nil {
		if err := json.Unmarshal(session.Params, &params); err != nil {
			log.Warnf("解析任务参数失败: trace_id=%s, sessionId=%s, error=%v", traceID, sessionId, err)
			params = make(map[string]interface{})
		}
	} else {
		params = make(map[string]interface{})
	}
	// Mask token fields in params to avoid leaking sensitive credentials
	maskParamsToken(params)

	// 构建返回数据
	source, sourceLabel := resolveTaskSource(session)
	detail := map[string]interface{}{
		"sessionId":      session.ID,
		"title":          decorateTaskTitle(session.Title, sourceLabel),
		"rawTitle":       session.Title,
		"status":         session.Status,
		"countryIsoCode": session.CountryIsoCode,
		"createdAt":      session.CreatedAt,
		"content":        session.Content,
		"params":         params,
		"taskType":       session.TaskType,
		"attachments":    attachments,
		"messages":       messageList,
		"source":         source,
		"sourceLabel":    sourceLabel,
	}
	if session.Username != username {
		delete(detail, "attachments")
	}

	log.Infof("获取任务详情成功: trace_id=%s, sessionId=%s, username=%s", traceID, sessionId, username)
	return detail, nil
}

// extractFileNameFromURL 从文件URL中提取原始文件名
func (tm *TaskManager) extractFileNameFromURL(url string) string {
	// 新的文件名格式: UUID_原始文件名.扩展名
	if strings.Contains(url, "/") {
		parts := strings.Split(url, "/")
		if len(parts) > 0 {
			fileName := parts[len(parts)-1]
			// 新的文件名格式: UUID_原始文件名.扩展名
			if strings.Contains(fileName, "_") {
				// 查找第一个下划线，之后的部分是原始文件名
				firstUnderscoreIndex := strings.Index(fileName, "_")
				if firstUnderscoreIndex > 0 {
					// 返回下划线后的部分作为原始文件名
					return fileName[firstUnderscoreIndex+1:]
				}
			}
			// 如果没有下划线，直接返回文件名
			return fileName
		}
	}
	return url
}

// DownloadFile 下载文件
func (tm *TaskManager) DownloadFile(sessionId string, fileUrl string, username string, c *gin.Context, traceID string) error {
	log.Infof("开始文件下载: trace_id=%s, sessionId=%s, fileUrl=%s, username=%s", traceID, sessionId, fileUrl, username)

	filename := strings.TrimLeft(fileUrl, "/")
	filePath, _ := filepath.Abs(filepath.Join(tm.fileConfig.UploadDir, filename))

	if !strings.HasPrefix(filePath, tm.fileConfig.UploadDir) {
		return fmt.Errorf("文件路径不合法")
	}

	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		log.Errorf("本地文件不存在: trace_id=%s, filePath=%s", traceID, filePath)
		return fmt.Errorf("文件不存在")
	}

	fileInfo, err := os.Stat(filePath)
	if err != nil {
		log.Errorf("获取文件信息失败: trace_id=%s, filePath=%s, error=%v", traceID, filePath, err)
		return fmt.Errorf("获取文件信息失败: %v", err)
	}

	log.Debugf("文件信息获取成功: trace_id=%s, filePath=%s, size=%d", traceID, filePath, fileInfo.Size())

	// 8. 设置响应头
	// 获取文件的MIME类型
	ext := filepath.Ext(filePath)
	mimeType := mime.TypeByExtension(ext)
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	// 设置Content-Type
	c.Header("Content-Type", mimeType)

	// 设置Content-Disposition，支持中文文件名
	// 使用UTF-8编码处理中文文件名
	encodedFileName := url.QueryEscape(filepath.Base(filePath))
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"; filename*=UTF-8''%s", encodedFileName, encodedFileName))

	// 设置Content-Length
	c.Header("Content-Length", fmt.Sprintf("%d", fileInfo.Size()))

	// 9. 打开文件并流式传输
	file, err := os.Open(filePath)
	if err != nil {
		log.Errorf("打开文件失败: trace_id=%s, filePath=%s, error=%v", traceID, filePath, err)
		return fmt.Errorf("打开文件失败: %v", err)
	}
	defer file.Close()

	// 10. 流式传输文件内容
	written, err := io.Copy(c.Writer, file)
	if err != nil {
		log.Errorf("文件传输失败: trace_id=%s, filePath=%s, error=%v", traceID, filePath, err)
		return fmt.Errorf("传输文件失败: %v", err)
	}
	log.Infof("文件下载成功: trace_id=%s, sessionId=%s, fileName=%s, fileSize=%d, transmittedSize=%d",
		traceID, sessionId, filePath, fileInfo.Size(), written)
	return nil
}

// maskParamsToken masks sensitive token fields in task params before returning to the client.
// It handles both single model object and list of model objects under the "model" key.
func maskParamsToken(params map[string]interface{}) {
	const masked = "********"
	maskModel := func(m interface{}) {
		if obj, ok := m.(map[string]interface{}); ok {
			if _, has := obj["token"]; has {
				obj["token"] = masked
			}
		}
	}
	if v, ok := params["model"]; ok {
		switch val := v.(type) {
		case map[string]interface{}:
			maskModel(val)
		case []interface{}:
			for _, item := range val {
				maskModel(item)
			}
		}
	}
	if v, ok := params["eval_model"]; ok {
		maskModel(v)
	}
}
