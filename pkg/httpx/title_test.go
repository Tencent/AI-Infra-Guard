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

// Package httpx title 提取测试
package httpx

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestExtractTitle_Normal 测试正常 HTML 提取 title
func TestExtractTitle_Normal(t *testing.T) {
	html := "<html><head><title>Hello World</title></head><body></body></html>"
	title := ExtractTitle(html)
	assert.Equal(t, "Hello World", title, "应提取出 title 内容")
}

// TestExtractTitle_Empty 测试无 title 标签时返回空字符串
func TestExtractTitle_Empty(t *testing.T) {
	html := "<html><head></head><body>no title here</body></html>"
	title := ExtractTitle(html)
	assert.Equal(t, "", title, "无 title 标签时应返回空字符串")
}

// TestExtractTitle_EmptyTag 测试 title 标签为空时返回空字符串
func TestExtractTitle_EmptyTag(t *testing.T) {
	html := "<html><head><title></title></head></html>"
	title := ExtractTitle(html)
	assert.Equal(t, "", title, "空 title 标签应返回空字符串")
}

// TestExtractTitle_CaseInsensitive 测试 title 标签大写也能匹配
func TestExtractTitle_CaseInsensitive(t *testing.T) {
	html := "<HTML><HEAD><TITLE>Case Test</TITLE></HEAD></HTML>"
	title := ExtractTitle(html)
	assert.Equal(t, "Case Test", title, "title 标签大写也应能正确提取")
}

// TestExtractTitle_WithAttributes 测试 title 标签带属性时也能提取
func TestExtractTitle_WithAttributes(t *testing.T) {
	html := `<html><head><title lang="zh">带属性标题</title></head></html>`
	title := ExtractTitle(html)
	assert.Equal(t, "带属性标题", title, "title 标签含属性时也应能正确提取")
}

// TestExtractTitle_HTMLEntities 测试 HTML 实体被正确反转义
func TestExtractTitle_HTMLEntities(t *testing.T) {
	html := "<html><head><title>AT&amp;T &lt;News&gt;</title></head></html>"
	title := ExtractTitle(html)
	// html.UnescapeString 应将 &amp; 转为 & , &lt; 转为 <
	assert.Equal(t, "AT&T <News>", title, "HTML 实体应被正确反转义")
}

// TestExtractTitle_MultipleTitle 测试多个 title 标签时只返回第一个
func TestExtractTitle_MultipleTitle(t *testing.T) {
	html := "<html><head><title>First</title></head><body><title>Second</title></body></html>"
	title := ExtractTitle(html)
	// 应只返回第一个 title
	assert.Equal(t, "First", title, "多个 title 标签时应只返回第一个")
}

// TestExtractTitle_EmptyInput 测试空字符串输入
func TestExtractTitle_EmptyInput(t *testing.T) {
	title := ExtractTitle("")
	assert.Equal(t, "", title, "空输入应返回空字符串")
}

// TestExtractTitle_ChineseTitle 测试中文 title 提取
func TestExtractTitle_ChineseTitle(t *testing.T) {
	html := "<html><head><title>腾讯安全平台</title></head></html>"
	title := ExtractTitle(html)
	assert.Equal(t, "腾讯安全平台", title, "中文 title 应正确提取")
}

// TestExtractTitle_MultiLine 测试 title 文本跨行时也能提取，并按浏览器规则折叠空白
func TestExtractTitle_MultiLine(t *testing.T) {
	html := "<html><head>\n<title>\n    Open WebUI\n    - Chat\n</title>\n</head></html>"
	title := ExtractTitle(html)
	assert.Equal(t, "Open WebUI - Chat", title, "跨行的 title 应被提取并折叠空白")

	// 实体编码的空白字符也应被折叠
	title = ExtractTitle("<title>Open&#10;WebUI&#9;</title>")
	assert.Equal(t, "Open WebUI", title, "实体编码的空白也应被折叠")
}

// TestExtractTitle_TagSplitAcrossLines 测试 title 开始标签自身跨行
func TestExtractTitle_TagSplitAcrossLines(t *testing.T) {
	html := "<html><head><title\n  data-rh=\"true\">Dashboard</title></head></html>"
	title := ExtractTitle(html)
	assert.Equal(t, "Dashboard", title, "开始标签跨行时也应能提取")
}

// TestExtractTitle_SimilarTagName 测试 <titlebar> 等名字以 title 开头的标签不被当作 title
func TestExtractTitle_SimilarTagName(t *testing.T) {
	html := "<html><body><titlebar>Not a title</titlebar><title>Real</title></body></html>"
	title := ExtractTitle(html)
	assert.Equal(t, "Real", title, "名字以 title 开头的其他标签不应被匹配")
}

// TestExtractTitle_MalformedTagDoesNotPanic 测试畸形 title 标签不会导致 panic。
// 扫描目标返回的内容不可信，开始标签里出现 "</" 时旧实现会越界切片并使整个进程崩溃。
func TestExtractTitle_MalformedTagDoesNotPanic(t *testing.T) {
	cases := []string{
		"<title</>X</title>",
		"<title data-x='</b>'>X</title>",
		"<title>",
		"</title><title>",
	}
	for _, html := range cases {
		assert.NotPanics(t, func() { ExtractTitle(html) }, "畸形输入不应 panic: %q", html)
	}
}

// TestExtractTitle_IgnoresFakeTitles 测试注释、脚本和样式里的假 title 不被当作页面标题。
// 指纹规则会匹配这个标题，假 title 若被提取就能伪造或掩盖指纹。
func TestExtractTitle_IgnoresFakeTitles(t *testing.T) {
	cases := []string{
		"<!-- <title>Fake</title> --><html><head><title>Real</title></head></html>",
		"<script>var s = '<title>Fake</title>';</script><title>Real</title>",
		"<style>/* <title>Fake</title> */</style><title>Real</title>",
		"<textarea><title>Fake</title></textarea><title>Real</title>",
	}
	for _, page := range cases {
		assert.Equal(t, "Real", ExtractTitle(page), "不应提取注释/脚本/样式/文本域里的假 title: %q", page)
	}
}

// TestExtractTitle_AttributeContainingGreaterThan 测试属性值里的 ">" 不会提前结束开始标签
func TestExtractTitle_AttributeContainingGreaterThan(t *testing.T) {
	assert.Equal(t, "Real", ExtractTitle(`<title data-x="a>b">Real</title>`))
}
