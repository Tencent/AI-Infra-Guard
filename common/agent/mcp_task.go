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
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Tencent/AI-Infra-Guard/common/utils"
	"github.com/Tencent/AI-Infra-Guard/internal/gologger"
)

type McpTask struct {
	Server string
}

func (m *McpTask) GetName() string {
	return TaskTypeMcpScan
}

func (m *McpTask) Execute(ctx context.Context, request TaskRequest, callbacks TaskCallbacks) error {
	type ScanMcpRequest struct {
		Content string `json:"-"`
		Model   struct {
			Model   string `json:"model"`
			Token   string `json:"token"`
			BaseUrl string `json:"base_url"`
		} `json:"model"`
		Headers map[string]string `json:"headers"`
	}

	var params ScanMcpRequest
	if err := json.Unmarshal(request.Params, &params); err != nil {
		return err
	}
	cleanup := utils.NewTempCleanup()
	defer cleanup.Close()
	params.Content = request.Content
	files := request.Attachments
	transport := "code" // code or url
	if len(files) > 0 || strings.Contains(request.Content, "github.com") {
		transport = "code"
	} else {
		transport = "url"
	}
	language := request.Language
	if language == "" {
		language = "zh"
	}

	var folder string
	var serverUrl string
	if transport == "code" {
		// 创建临时目录用于存储上传的文件
		tempDir := "uploads"
		if err := os.MkdirAll(tempDir, 0755); err != nil {
			gologger.Errorf("%s: %v", "createTempDir", err)
			return err
		}
		if len(files) > 0 {
			// 远程下载
			for _, file := range files {
				// 下载文件
				ext := ""
				supports := []string{".zip", ".tar.gz", ".tgz", ".whl"}
				for _, support := range supports {
					if strings.HasSuffix(file, support) {
						ext = support
						break
					}
				}
				if ext == "" {
					gologger.Errorln("Unsupported file type", strings.Join(supports, ","))
					continue
				}

				fileName := filepath.Join(tempDir, fmt.Sprintf("tmp-%d%s", time.Now().UnixMicro(), ext))
				cleanup.Add(fileName)
				err := utils.DownloadFile(m.Server, request.SessionId, file, fileName)
				if err != nil {
					return fmt.Errorf("download failed: %v", err)
				}
				extractPath, _ := filepath.Abs(filepath.Join(tempDir, fmt.Sprintf("tmp-%d", time.Now().UnixMicro())))
				cleanup.Add(extractPath)
				switch ext {
				case ".zip", ".whl":
					err = utils.ExtractZipFile(fileName, extractPath)
				case ".tgz", ".tar.gz":
					err = utils.ExtractTGZ(fileName, extractPath)
				default:
					return errors.New("Unsupported file type: " + strings.Join(supports, ","))
				}
				if err != nil {
					return errors.New(fmt.Sprintf("extract failed: %v", err))
				}
				folder = extractPath
			}
		} else {
			extractPath, _ := filepath.Abs(filepath.Join(tempDir, fmt.Sprintf("tmp-%d", time.Now().UnixMicro())))
			cleanup.Add(extractPath)
			err := utils.GitClone(params.Content, extractPath, 10*time.Minute)
			if err != nil {
				return fmt.Errorf("clone failed: %v", err)
			}
			folder = extractPath
		}

		// 判断文件夹是否存在
		if info, err := os.Stat(folder); os.IsNotExist(err) || !info.IsDir() {
			return fmt.Errorf("folder does not exist or is not a directory: %s", folder)
		}
	} else if transport == "url" {
		// Extract pure URL from user input (user may type "帮我扫描 https://..." with a prefix)
		urlRe := regexp.MustCompile(`https?://[^\s]+`)
		if match := urlRe.FindString(params.Content); match != "" {
			serverUrl = match
		} else {
			serverUrl = params.Content
		}
	}

	var argv []string = make([]string, 0)
	argv = append(argv, "run", "--no-project", "main.py")
	argv = append(argv, "--model", params.Model.Model)
	argv = append(argv, "--base_url", params.Model.BaseUrl)
	// mcp-scan reads LLM_API_KEY from the environment when --api_key is absent.
	// Keeping the key out of argv means it never shows up in ps or the command log.
	// Only set it when non-empty so an inherited LLM_API_KEY still works.
	var credentialEnv []string
	if params.Model.Token != "" {
		credentialEnv = append(credentialEnv, "LLM_API_KEY="+params.Model.Token)
	}
	argv = append(argv, "--prompt", params.Content)
	argv = append(argv, "--debug")
	argv = append(argv, "--aig-mode")
	argv = append(argv, "--language", language)
	// MCP headers often carry auth credentials (Authorization, X-Api-Key).
	// Pass them as JSON through the environment instead of argv, so they are
	// not exposed via ps / /proc or the command log.
	if len(params.Headers) > 0 {
		headersJSON, err := json.Marshal(params.Headers)
		if err != nil {
			return fmt.Errorf("encode mcp headers: %v", err)
		}
		credentialEnv = append(credentialEnv, "AIG_MCP_HEADERS="+string(headersJSON))
	}

	var taskTitles []string
	if transport == "code" {
		argv = append(argv, "--repo", folder)
		if language == "en" {
			taskTitles = []string{
				"Info Collection",
				"Code Audit",
				"Vulnerability Review",
			}
		} else {
			taskTitles = []string{
				"信息收集",
				"代码审计",
				"漏洞整理",
			}
		}
	} else if transport == "url" {
		argv = append(argv, "--server_url", serverUrl)
		if language == "en" {
			taskTitles = []string{
				"Info Collection",
				"Malicious Testing",
				"Vulnerability Testing",
				"Vulnerability Review",
			}
		} else {
			taskTitles = []string{
				"信息收集",
				"恶意行为检测",
				"漏洞检测",
				"漏洞整理",
			}
		}
	}

	var tasks []SubTask
	//taskTitles := []string{
	//	"信息收集",
	//	"代码审计",
	//	"漏洞整理",
	//}

	for i, title := range taskTitles {
		tasks = append(tasks, CreateSubTask(SubTaskStatusTodo, title, 0, strconv.Itoa(i+1)))
	}
	callbacks.PlanUpdateCallback(tasks)
	config := CmdConfig{StatusId: ""}
	mcpDir, err := utils.ResolveMcpScanDir()
	if err != nil {
		return fmt.Errorf("resolve mcp-scan directory: %v", err)
	}
	uvBin, err := utils.ResolveUvBin()
	if err != nil {
		return fmt.Errorf("resolve uv binary: %v", err)
	}
	err = utils.RunCmdWithContext(ctx, mcpDir, uvBin, argv, func(line string) {
		ParseStdoutLine(m.Server, mcpDir, tasks, line, callbacks, &config, false)
	}, credentialEnv...)
	return err
}
