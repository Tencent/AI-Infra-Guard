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

package database

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	publicUserUsername = "public_user"
	demoTestUsername   = "demo-test"
)

// User 用户表（扩展版本）
type User struct {
	UserID     string `gorm:"primaryKey;column:user_id" json:"user_id"`
	Username   string `gorm:"column:username;not null;uniqueIndex" json:"username"`        // 用户名（唯一）
	Email      string `gorm:"column:email;not null;uniqueIndex" json:"email"`              // 邮箱（唯一）
	IsActive   bool   `gorm:"column:is_active;not null;default:true" json:"is_active"`     // 是否激活
	FirstLogin bool   `gorm:"column:first_login;not null;default:true" json:"first_login"` // 是否首次登录，默认true
	CreatedAt  int64  `gorm:"column:created_at;not null" json:"created_at"`                // 创建时间
}

// Session 会话表（一个会话对应一个任务）
type Session struct {
	ID              string         `gorm:"primaryKey;column:id" json:"id"` // 会话ID，也是任务ID
	Username        string         `gorm:"column:username;not null" json:"username"`
	Title           string         `gorm:"column:title" json:"title"`
	TaskType        string         `gorm:"column:task_type;not null" json:"task_type"`            // 任务类型
	Content         string         `gorm:"column:content;not null" json:"content"`                // 任务内容
	Params          datatypes.JSON `gorm:"column:params" json:"params"`                           // 任务参数
	Attachments     datatypes.JSON `gorm:"column:attachments" json:"attachments"`                 // 附件
	Status          string         `gorm:"column:status;not null;default:'todo'" json:"status"`   // todo, doing, done, error
	AssignedAgent   string         `gorm:"column:assigned_agent" json:"assigned_agent"`           // 分配的Agent
	ParentSessionID string         `gorm:"column:parent_session_id" json:"parentSessionId"`       // 由哪个任务重扫/复验而来
	RescanKind      string         `gorm:"column:rescan_kind;default:'normal'" json:"rescanKind"` // normal | rescan | reverify
	CountryIsoCode  string         `gorm:"column:contry_iso_code" json:"countryIsoCode"`          // 标识语言
	StartedAt       *int64         `gorm:"column:started_at" json:"started_at"`                   // 时间戳毫秒级
	CompletedAt     *int64         `gorm:"column:completed_at" json:"completed_at"`               // 时间戳毫秒级
	CreatedAt       int64          `gorm:"column:created_at;not null" json:"created_at"`          // 时间戳毫秒级
	UpdatedAt       int64          `gorm:"column:updated_at;not null" json:"updated_at"`          // 时间戳毫秒级

	// 关联关系
	User     User          `gorm:"foreignKey:Username" json:"user"`
	Messages []TaskMessage `gorm:"foreignKey:SessionID" json:"messages"` // 直接关联到Session
	Share    bool          `gorm:"column:share;not null;default:false" json:"share"`
}

// TaskMessage 任务消息表（存储所有类型的事件消息）
type TaskMessage struct {
	ID        string         `gorm:"primaryKey;column:id" json:"id"`               // 消息ID（前端生成的对话ID）
	SessionID string         `gorm:"column:session_id;not null" json:"session_id"` // 会话ID（也是任务ID）
	Type      string         `gorm:"column:type;not null" json:"type"`             // liveStatus, planUpdate, statusUpdate, toolUsed等
	EventData datatypes.JSON `gorm:"column:event_data;not null" json:"event_data"` // 存储事件的具体数据
	Timestamp int64          `gorm:"column:timestamp;not null" json:"timestamp"`
	CreatedAt int64          `gorm:"column:created_at;not null" json:"created_at"` // 时间戳毫秒级

	// 关联关系
	Session Session `gorm:"foreignKey:SessionID" json:"session"`
}

// TaskStore 任务数据存储
type TaskStore struct {
	db *gorm.DB
}

// NewTaskStore 创建新的TaskStore实例
func NewTaskStore(db *gorm.DB) *TaskStore {
	return &TaskStore{db: db}
}

// ResetRunningTasks 重置运行中的任务为失败
func (s *TaskStore) ResetRunningTasks() error {
	return s.db.Model(&Session{}).Where("status = 'doing' or status = 'failed'").Updates(map[string]interface{}{
		"status":     "error",
		"updated_at": time.Now().UnixMilli(),
	}).Error
}

// GetReverifyChildren returns internal re-verify derived sessions.
func (s *TaskStore) GetReverifyChildren() ([]*Session, error) {
	var sessions []*Session
	err := s.db.Where("rescan_kind = ? AND parent_session_id IS NOT NULL AND parent_session_id <> ''", "reverify").Find(&sessions).Error
	if err != nil {
		return nil, err
	}
	return sessions, nil
}

// GetSessionReverifyMeta returns the rescan kind and parent of a session.
// Terminal-event handling uses it to decide whether a row is an internal
// re-verify task before entering the claim transaction, so normal tasks never
// depend on that transaction. Params are read by the claim itself.
func (s *TaskStore) GetSessionReverifyMeta(id string) (kind, parent string, err error) {
	var session Session
	if err := s.db.Select("rescan_kind", "parent_session_id").Where("id = ?", id).Take(&session).Error; err != nil {
		return "", "", err
	}
	return session.RescanKind, session.ParentSessionID, nil
}

// HasActiveChild reports whether a derived session created from parentID with
// the given rescan kind is still pending or running. Rescan creation uses this
// to reject duplicate concurrent requests instead of launching the same heavy
// scan twice.
func (s *TaskStore) HasActiveChild(parentID string, kind string) (bool, error) {
	if parentID == "" || kind == "" {
		return false, nil
	}
	var count int64
	err := s.db.Model(&Session{}).
		Where("parent_session_id = ? AND rescan_kind = ? AND status IN ?", parentID, kind, []string{"todo", "doing"}).
		Count(&count).Error
	return count > 0, err
}

// HasActiveReverifyChild reports whether an active re-verify child for the same
// (target, cve) already exists, so duplicate requests cannot launch the same
// scan several times and write conflicting conclusions.
func (s *TaskStore) HasActiveReverifyChild(parentID, target, cve string) (bool, error) {
	if parentID == "" || target == "" || cve == "" {
		return false, nil
	}
	var children []*Session
	err := s.db.Select("params").
		Where("parent_session_id = ? AND rescan_kind = ? AND status IN ?", parentID, "reverify", []string{"todo", "doing"}).
		Find(&children).Error
	if err != nil {
		return false, err
	}
	for _, c := range children {
		var p struct {
			Target string `json:"reverify_target"`
			CVE    string `json:"reverify_cve"`
		}
		if len(c.Params) == 0 || json.Unmarshal(c.Params, &p) != nil {
			continue
		}
		if p.Target == target && p.CVE == cve {
			return true, nil
		}
	}
	return false, nil
}

// HasReverifyConclusion reports whether a conclusion for derivedID was already
// written onto sourceID. Orphan cleanup uses it to avoid writing a second
// conclusion for a leftover row.
func (s *TaskStore) HasReverifyConclusion(sourceID, derivedID string) (bool, error) {
	if sourceID == "" || derivedID == "" {
		return false, nil
	}
	messages, err := s.GetSessionEventsByType(sourceID, "reverifyResult")
	if err != nil {
		return false, err
	}
	for _, m := range messages {
		var event struct {
			Result struct {
				DerivedSessionID string `json:"derivedSessionId"`
			} `json:"result"`
		}
		if err := json.Unmarshal(m.EventData, &event); err != nil {
			continue
		}
		if event.Result.DerivedSessionID == derivedID {
			return true, nil
		}
	}
	return false, nil
}

// ResetPendingChildren marks derived tasks left in todo by a crash as error, so
// a half-created child cannot block future rescans of its source.
func (s *TaskStore) ResetPendingChildren() error {
	now := time.Now().UnixMilli()
	return s.db.Model(&Session{}).
		Where("parent_session_id IS NOT NULL AND parent_session_id <> '' AND status = ?", "todo").
		Updates(map[string]interface{}{
			"status":       "error",
			"updated_at":   now,
			"completed_at": &now,
		}).Error
}

// ConcludeReverify atomically removes an internal re-verify derived session and
// appends the conclusion built by build to its source session, in one
// transaction. Deleting the derived row is the claim: when several terminal
// paths race (result event, error event, terminate, agent disconnect, restart),
// exactly one caller gets claimed=true and therefore exactly one conclusion is
// written. Claiming and writing the conclusion share a transaction, so a crash
// can never leave a source waiting without its conclusion. When the source
// session no longer exists the derived task is still removed, but conclusion is
// nil. The decision to conclude comes from the DB row, not from client-supplied
// in-memory params. Transient SQLite busy/locked errors are retried.
func (s *TaskStore) ConcludeReverify(id string, build func(sourceID string, params datatypes.JSON) *TaskMessage) (sourceID string, conclusion *TaskMessage, claimed bool, err error) {
	if id == "" {
		return "", nil, false, nil
	}
	const attempts = 3
	for attempt := 0; attempt < attempts; attempt++ {
		var txSource string
		var txConclusion *TaskMessage
		var txClaimed bool
		err = s.db.Transaction(func(tx *gorm.DB) error {
			var session Session
			selectErr := tx.Select("rescan_kind", "parent_session_id", "params").Where("id = ?", id).Take(&session).Error
			if errors.Is(selectErr, gorm.ErrRecordNotFound) {
				return nil
			}
			if selectErr != nil {
				return selectErr
			}
			if session.RescanKind != "reverify" || session.ParentSessionID == "" {
				return nil
			}

			// Delete dependent messages first so the claim stays valid if
			// foreign-key enforcement is ever enabled.
			if err := tx.Where("session_id = ?", id).Delete(&TaskMessage{}).Error; err != nil {
				return err
			}
			// The conditional delete is the claim; a concurrent terminal path
			// sees zero affected rows and must not write a second conclusion.
			res := tx.Where("id = ? AND rescan_kind = ?", id, "reverify").Delete(&Session{})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return nil
			}
			txSource, txClaimed = session.ParentSessionID, true

			var source Session
			if err := tx.Select("id").Where("id = ?", txSource).Take(&source).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				return err
			}
			if build == nil {
				return nil
			}
			txConclusion = build(txSource, session.Params)
			if txConclusion == nil {
				return nil
			}
			txConclusion.CreatedAt = time.Now().UnixMilli()
			if err := tx.Create(txConclusion).Error; err != nil {
				return err
			}
			return nil
		})
		if err == nil {
			return txSource, txConclusion, txClaimed, nil
		}
		if attempt < attempts-1 {
			time.Sleep(time.Duration(attempt+1) * 20 * time.Millisecond)
		}
	}
	return "", nil, false, err
}

// Init 自动迁移任务相关表结构
func (s *TaskStore) Init() error {
	if err := s.db.AutoMigrate(&User{}, &Session{}, &TaskMessage{}); err != nil {
		return err
	}
	return s.createIndexes()
}

// createIndexes 创建查询优化索引
func (s *TaskStore) createIndexes() error {
	indexes := []string{
		// Session 表索引
		"CREATE INDEX IF NOT EXISTS idx_sessions_username_created ON sessions(username, created_at DESC)",
		"CREATE INDEX IF NOT EXISTS idx_sessions_username_tasktype ON sessions(username, task_type)",
		"CREATE INDEX IF NOT EXISTS idx_sessions_status ON sessions(status)",
		"CREATE INDEX IF NOT EXISTS idx_sessions_parent ON sessions(parent_session_id)",
		"CREATE INDEX IF NOT EXISTS idx_sessions_rescan_kind ON sessions(rescan_kind)",
		// TaskMessage 表索引
		"CREATE INDEX IF NOT EXISTS idx_taskmessages_session_timestamp ON task_messages(session_id, timestamp)",
		"CREATE INDEX IF NOT EXISTS idx_taskmessages_session_type ON task_messages(session_id, type)",
	}

	for _, sql := range indexes {
		if err := s.db.Exec(sql).Error; err != nil {
			return fmt.Errorf("创建索引失败: %s, error: %v", sql, err)
		}
	}
	return nil
}

// CreateUser 创建用户
func (s *TaskStore) CreateUser(user *User) error {
	now := time.Now().UnixMilli()
	user.CreatedAt = now
	return s.db.Create(user).Error
}

// GetUser 获取用户信息
func (s *TaskStore) GetUser(username string) (*User, error) {
	var user User
	err := s.db.First(&user, "username = ?", username).Error
	if err != nil {
		return nil, err
	}
	return &user, nil
}

// GetUserByEmail 根据邮箱获取用户
func (s *TaskStore) GetUserByEmail(email string) (*User, error) {
	var user User
	err := s.db.First(&user, "email = ?", email).Error
	if err != nil {
		return nil, err
	}
	return &user, nil
}

// CheckUserExists 检查用户是否存在
func (s *TaskStore) CheckUserExists(email string) (bool, error) {
	var count int64
	err := s.db.Model(&User{}).Where(" email = ?", email).Count(&count).Error
	return count > 0, err
}

// CreateSession 创建会话（包含任务信息）
func (s *TaskStore) CreateSession(session *Session) error {
	now := time.Now().UnixMilli()
	session.CreatedAt = now
	session.UpdatedAt = now
	return s.db.Create(session).Error
}

// GetSession 获取会话信息
func (s *TaskStore) GetSession(id string) (*Session, error) {
	var session Session
	err := s.db.Preload("User").Preload("Messages").First(&session, "id = ?", id).Error
	if err != nil {
		return nil, err
	}
	return &session, nil
}

// GetSessionStatus reads only the status column. Agent event handling calls
// this once per event; loading the session's entire message history here makes
// a long task O(n^2) in DB rows and JSON decoding.
func (s *TaskStore) GetSessionStatus(id string) (string, error) {
	var session Session
	if err := s.db.Select("status").Where("id = ?", id).Take(&session).Error; err != nil {
		return "", err
	}
	return session.Status, nil
}

// GetSessionHeader reads the columns used by the status endpoint without
// preloading Messages. The endpoint only returns status, title and timestamps,
// so loading the whole event history is unnecessary.
func (s *TaskStore) GetSessionHeader(id string) (*Session, error) {
	var session Session
	err := s.db.Select("id", "status", "title", "created_at", "updated_at").
		Where("id = ?", id).
		Take(&session).Error
	if err != nil {
		return nil, err
	}
	return &session, nil
}

// SetShare 设置会话共享
func (s *TaskStore) SetShare(sessionID string, share bool) error {
	return s.db.Model(&Session{}).Where("id = ?", sessionID).Update("share", share).Error
}

// UpdateSessionStatus 更新会话状态
func (s *TaskStore) UpdateSessionStatus(id string, status string) error {
	now := time.Now().UnixMilli()
	updates := map[string]interface{}{
		"status":     status,
		"updated_at": now,
	}

	if status == "doing" {
		updates["started_at"] = &now
	} else if status == "done" || status == "error" || status == "terminated" {
		updates["completed_at"] = &now
	}

	return s.db.Model(&Session{}).Where("id = ?", id).Updates(updates).Error
}

// UpdateSessionAssignedAgent 更新会话的分配Agent和开始时间
func (s *TaskStore) UpdateSessionAssignedAgent(sessionID string, agentID string) error {
	now := time.Now().UnixMilli()
	updates := map[string]interface{}{
		"assigned_agent": agentID,
		"status":         "doing",
		"started_at":     &now,
	}

	return s.db.Model(&Session{}).Where("id = ?", sessionID).Updates(updates).Error
}

// UpdateSession 更新会话信息
func (s *TaskStore) UpdateSession(sessionID string, updates map[string]interface{}) error {
	// 添加更新时间
	updates["updated_at"] = time.Now().UnixMilli()
	return s.db.Model(&Session{}).Where("id = ?", sessionID).Updates(updates).Error
}

// DeleteSession 删除会话
func (s *TaskStore) DeleteSession(sessionID string) error {
	return s.db.Delete(&Session{}, "id = ?", sessionID).Error
}

// DeleteSessionMessages 删除会话的所有消息
func (s *TaskStore) DeleteSessionMessages(sessionID string) error {
	return s.db.Where("session_id = ?", sessionID).Delete(&TaskMessage{}).Error
}

func (s *TaskStore) DeleteUser(email string) error {
	return s.db.Where("email = ?", email).Delete(&User{}).Error
}

// UpdateUserFirstLogin 更新用户的首次登录状态
func (s *TaskStore) UpdateUserFirstLogin(username string, firstLogin bool) error {
	return s.db.Model(&User{}).Where("username = ?", username).Update("first_login", firstLogin).Error
}

// DeleteSessionWithMessages 使用事务删除会话及其所有消息
func (s *TaskStore) DeleteSessionWithMessages(sessionID string) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		// 1. 删除会话的所有消息
		if err := tx.Where("session_id = ?", sessionID).Delete(&TaskMessage{}).Error; err != nil {
			return fmt.Errorf("删除会话消息失败: %v", err)
		}

		// 2. 删除会话记录
		if err := tx.Delete(&Session{}, "id = ?", sessionID).Error; err != nil {
			return fmt.Errorf("删除会话记录失败: %v", err)
		}

		return nil
	})
}

// CreateTaskMessage 创建任务消息
func (s *TaskStore) CreateTaskMessage(message *TaskMessage) error {
	now := time.Now().UnixMilli()
	message.CreatedAt = now
	return s.db.Create(message).Error
}

// GetSessionMessages 获取会话的所有消息
func (s *TaskStore) GetSessionMessages(sessionID string) ([]*TaskMessage, error) {
	var messages []*TaskMessage
	err := s.db.Where("session_id = ?", sessionID).Order("timestamp ASC").Find(&messages).Error
	if err != nil {
		return nil, err
	}
	return messages, nil
}

// GetUserSessions 获取用户的所有会话
func (s *TaskStore) GetUserSessions(username string) ([]*Session, error) {
	var sessions []*Session
	err := s.visibleSessionsQuery(username).
		Order("created_at DESC").
		Find(&sessions).Error
	if err != nil {
		return nil, err
	}
	return sessions, nil
}

// GetUserSessionsByType 获取用户的会话，支持可选的任务类型过滤
func (s *TaskStore) GetUserSessionsByType(username string, taskType string) ([]*Session, error) {
	query := s.visibleSessionsQuery(username)

	// 如果指定了任务类型，添加类型过滤
	if taskType != "" {
		query = query.Where("task_type = ?", taskType)
	}

	var sessions []*Session
	err := query.Order("created_at DESC").Find(&sessions).Error
	if err != nil {
		return nil, err
	}
	return sessions, nil
}

// StoreEvent 存储事件消息
func (s *TaskStore) StoreEvent(id string, sessionID string, eventType string, eventData interface{}, timestamp int64) error {
	// 将事件数据序列化为JSON
	eventJSON, err := json.Marshal(eventData)
	if err != nil {
		return err
	}

	message := &TaskMessage{
		ID:        id,
		SessionID: sessionID,
		Type:      eventType,
		EventData: datatypes.JSON(eventJSON),
		Timestamp: timestamp,
	}

	return s.CreateTaskMessage(message)
}

// GetSessionEvents 获取会话的所有事件
func (s *TaskStore) GetSessionEvents(sessionID string) ([]*TaskMessage, error) {
	return s.GetSessionMessages(sessionID)
}

// GetSessionEventsByType 根据类型获取会话事件
func (s *TaskStore) GetSessionEventsByType(sessionID string, eventType string) ([]*TaskMessage, error) {
	var messages []*TaskMessage
	err := s.db.Where("session_id = ? AND type = ?", sessionID, eventType).Order("timestamp ASC").Find(&messages).Error
	if err != nil {
		return nil, err
	}
	return messages, nil
}

// GetLatestSessionEventByType returns the newest event of a type. Task result
// retrieval wants the final result, not the first one written.
func (s *TaskStore) GetLatestSessionEventByType(sessionID string, eventType string) (*TaskMessage, error) {
	var message TaskMessage
	err := s.db.Where("session_id = ? AND type = ?", sessionID, eventType).
		Order("timestamp DESC, created_at DESC").
		Take(&message).Error
	if err != nil {
		return nil, err
	}
	return &message, nil
}

// SearchUserSessionsSimple 使用单个查询参数搜索用户的会话，支持在title、content、task_type字段中搜索
func (s *TaskStore) SearchUserSessionsSimple(username string, searchParams SimpleSearchParams) ([]*Session, int64, error) {
	query := s.visibleSessionsQuery(username)

	// 如果指定了任务类型，添加类型过滤
	if searchParams.TaskType != "" {
		query = query.Where("task_type = ?", searchParams.TaskType)
	}

	// 如果有查询关键词，在多个字段中搜索
	if searchParams.Query != "" {
		query = query.Where("(title LIKE ? OR content LIKE ? OR task_type LIKE ?)",
			"%"+searchParams.Query+"%",
			"%"+searchParams.Query+"%",
			"%"+searchParams.Query+"%")
	}

	// 获取总数
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	// 应用分页和排序
	var sessions []*Session
	err := query.Order("created_at DESC").
		Offset((searchParams.Page - 1) * searchParams.PageSize).
		Limit(searchParams.PageSize).
		Find(&sessions).Error

	if err != nil {
		return nil, 0, err
	}

	return sessions, total, nil
}

func (s *TaskStore) visibleSessionsQuery(username string) *gorm.DB {
	query := s.db.Model(&Session{})

	var visible *gorm.DB
	if username == publicUserUsername || username == "" {
		visible = query.Where(
			"(username = ? OR username = ? OR share = ?)",
			publicUserUsername,
			demoTestUsername,
			true,
		)
	} else {
		visible = query.Where(
			"(username = ? OR username = ?)",
			username,
			demoTestUsername,
		)
	}

	// Re-verify derived tasks are internal and must not appear in lists/search.
	// The column is nullable for old rows, so NULL is only excluded when it is
	// explicitly 'reverify'.
	return visible.Where("(rescan_kind IS NULL OR rescan_kind <> ?)", "reverify")
}

// SimpleSearchParams 简化搜索参数结构
type SimpleSearchParams struct {
	Query    string `json:"query"`     // 查询关键词，将在title、content、task_type字段中搜索
	TaskType string `json:"task_type"` // 任务类型过滤
	Page     int    `json:"page"`      // 页码
	PageSize int    `json:"page_size"` // 每页大小
}

// generateMessageID 生成消息ID
func generateMessageID() string {
	return time.Now().Format("20060102150405") + "_" + fmt.Sprintf("%d", time.Now().UnixNano())
}
