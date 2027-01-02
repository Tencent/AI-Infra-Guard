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

// Package preload 漏洞指纹判断golang语言写法
package preload

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/Tencent/AI-Infra-Guard/common/fingerprints/parser"
	"github.com/Tencent/AI-Infra-Guard/internal/gologger"
	"github.com/Tencent/AI-Infra-Guard/pkg/httpx"
	"github.com/remeh/sizedwaitgroup"
)

// FingerPrintFunc 指纹识别接口
// 实现此接口可以添加自定义的指纹识别逻辑
type FingerPrintFunc interface {
	Match(httpx *httpx.HTTPX, uri string) bool
	GetVersion(httpx *httpx.HTTPX, uri string) (string, error)
	Name() string
}

// CollectedFpReqs 返回所有已注册的指纹识别实现
func CollectedFpReqs() []FingerPrintFunc {
	return []FingerPrintFunc{
		Mlflow{},
	}
}

// FpResult 指纹结构体
type FpResult struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Type    string `json:"type,omitempty"`
}

// Runner 指纹识别运行器
// 用于执行指纹识别任务
type Runner struct {
	hp  *httpx.HTTPX
	fps []parser.FingerPrint
}

// New 创建新的Runner实例
func New(hp *httpx.HTTPX, fps parser.FingerPrints) *Runner {
	r := &Runner{hp, fps}
	return r
}

// RunFpReqs 执行指纹识别
// uri: 目标URL
// concurrent: 并发数
// faviconHash: favicon图标的hash值
// 返回识别到的指纹结果列表
func (r *Runner) RunFpReqs(uri string, concurrent int, faviconHash int32) []FpResult {
	wg := sizedwaitgroup.New(concurrent)
	mux := sync.Mutex{}
	ret := make([]FpResult, 0)
	uri = fingerprintBaseURL(uri)

	indexCache, _ := r.hp.Get(uri+"/", nil)

	for _, fp := range r.fps {
		wg.Add()
		go func(fp parser.FingerPrint) {
			defer wg.Done()
			var resp *httpx.Response
			var err error
			for _, req := range fp.Http {
				if req.Path == "/" && req.Method == "GET" {
					resp = indexCache
				} else {
					if req.Method == "POST" {
						resp, err = r.hp.POST(uri+req.Path, req.Data, nil)
					} else {
						resp, err = r.hp.Get(uri+req.Path, nil)
					}
					if err != nil {
						gologger.WithError(err).Debugln("请求失败")
						continue
					}
				}
				if resp == nil {
					continue
				}
				sum := sha256.Sum256(resp.Data)
				respHash := hex.EncodeToString(sum[:])
				fpConfig := parser.Config{
					Body:   resp.DataStr,
					Header: resp.GetHeaderRaw(),
					Icon:   faviconHash,
					Hash:   respHash,
				}

				matched := false
				if len(req.GetDsl()) == 0 {
					matched = true
				} else {
					for _, dsl := range req.GetDsl() {
						if parser.Eval(&fpConfig, dsl) {
							matched = true
							break
						}
					}
				}

				if matched {
					name := fp.Info.Name
					version := ""
					version, err := EvalFpVersion(uri, r.hp, fp)
					if err != nil {
						gologger.WithError(err).Errorln("获取版本失败")
					}
					mux.Lock()
					type_, ok := fp.Info.Metadata["type"]
					if !ok {
						type_ = ""
					}
					ret = append(ret, FpResult{
						Name:    name,
						Version: version,
						Type:    type_,
					})
					mux.Unlock()
					// One match identifies the component. Probing the remaining
					// paths would only append duplicates that Deduplication
					// drops, and rerun every version request each time.
					break
				}
			}
		}(fp)
	}
	for _, fpReq := range CollectedFpReqs() {
		wg.Add()
		go func(fpReq FingerPrintFunc) {
			defer wg.Done()
			if fpReq.Match(r.hp, uri) {
				fpresult := FpResult{
					Name:    fpReq.Name(),
					Version: "",
					Type:    "",
				}
				version, err := fpReq.GetVersion(r.hp, uri)
				if err == nil {
					fpresult.Version = version
				}
				mux.Lock()
				ret = append(ret, fpresult)
				mux.Unlock()
			}
		}(fpReq)
	}
	wg.Wait()
	ret = r.Deduplication(ret)
	return ret
}

// fingerprintBaseURL returns the part of a target URL that rule paths are
// appended to. A query or fragment (e.g. "http://host:3000/#/login" copied from
// a browser) has to go: "#/login" + "/api/version" stays inside the fragment,
// so every probe would request the index page.
func fingerprintBaseURL(uri string) string {
	if i := strings.IndexAny(uri, "?#"); i >= 0 {
		uri = uri[:i]
	}
	return strings.TrimRight(uri, "/")
}

// Deduplication 对指纹识别结果进行去重
// 如果存在相同名称的指纹，保留版本号不为空的结果
func (r *Runner) Deduplication(results []FpResult) []FpResult {
	var ret []FpResult
	var dup = make(map[string]string)
	for _, result := range results {
		_, ok := dup[result.Name]
		if !ok {
			dup[result.Name] = result.Version
			ret = append(ret, result)
		} else {
			if result.Version != "" && dup[result.Name] != result.Version {
				dup[result.Name] = result.Version
				// 删除原来
				for i, v := range ret {
					if v.Name == result.Name {
						ret = append(ret[:i], ret[i+1:]...)
						break
					}
				}
				ret = append(ret, result)
			}
		}
	}
	return ret
}

// GetFps 获取当前Runner中的所有指纹规则
func (r *Runner) GetFps() []parser.FingerPrint {
	return r.fps
}

// EvalFpVersion 获取指定指纹的版本信息
// 通过正则表达式从响应中提取版本号
func EvalFpVersion(uri string, hp *httpx.HTTPX, fp parser.FingerPrint) (string, error) {
	fuzzyRanges := make([]versionRange, 0)

	for _, req := range fp.Version {
		var (
			resp *httpx.Response
			err  error
		)

		switch strings.ToUpper(req.Method) {
		case "POST":
			resp, err = hp.POST(uri+req.Path, req.Data, nil)
		default:
			resp, err = hp.Get(uri+req.Path, nil)
		}
		if err != nil {
			gologger.WithError(err).Errorln("请求失败")
			continue
		}
		if resp == nil {
			continue
		}

		sum := sha256.Sum256(resp.Data)
		respHash := hex.EncodeToString(sum[:])
		fpConfig := &parser.Config{
			Body:   resp.DataStr,
			Header: resp.GetHeaderRaw(),
			Icon:   0,
			Hash:   respHash,
		}

		matched := false
		if len(req.GetDsl()) == 0 {
			matched = true
		} else {
			for _, dsl := range req.GetDsl() {
				if parser.Eval(fpConfig, dsl) {
					matched = true
					break
				}
			}
		}
		if !matched {
			continue
		}

		if strings.TrimSpace(req.VersionRange) == "" {
			version := ""
			if req.Extractor.Regex != "" {
				compileRegex, err := regexp.Compile("(?i)" + req.Extractor.Regex)
				if err != nil {
					gologger.WithError(err).Errorln("compile regex error", req.Extractor.Regex)
				} else {
					index, err := strconv.Atoi(req.Extractor.Group)
					if err != nil {
						gologger.WithError(err).Errorln("parse part error", req.Extractor.Part)
					} else {
						body := fpConfig.Body
						if req.Extractor.Part == "header" {
							body = fpConfig.Header
						}
						submatches := compileRegex.FindStringSubmatch(body)
						if len(submatches) > 0 {
							if index < 0 || index >= len(submatches) {
								index = len(submatches) - 1
							}
							version = submatches[index]
						}
					}
				}
			}
			if version != "" {
				return version, nil
			}
			continue
		}

		vr, err := parseVersionRange(req.VersionRange)
		if err != nil {
			gologger.WithError(err).Errorln("parse version range error", req.VersionRange)
			continue
		}
		fuzzyRanges = append(fuzzyRanges, vr)
	}

	if len(fuzzyRanges) > 0 {
		if vr, ok := intersectVersionRanges(fuzzyRanges); ok {
			return vr.String(), nil
		}
	}

	return "", nil
}
