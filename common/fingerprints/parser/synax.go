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

// Package parser 实现AST语法解析
package parser

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/Tencent/AI-Infra-Guard/internal/gologger"

	vv "github.com/hashicorp/go-version"
)

// Exp 定义了表达式接口
// 所有表达式类型都需要实现 Name() 方法
type Exp interface {
	Name() string
}

// Rule 表示一个规则，包含多个表达式
type Rule struct {
	root Exp
}

type dslExp struct {
	op        string
	left      string
	right     string
	cacheRegx *regexp.Regexp
}

func (d dslExp) Name() string {
	return "dslExp"
}

type logicExp struct {
	op    string
	left  Exp
	right Exp
}

func (l logicExp) Name() string {
	return "logicExp"
}

type bracketExp struct {
	inner Exp
}

func (b bracketExp) Name() string {
	return "bracketExp"
}

// TransFormExp 将token序列转换为表达式规则
// 输入tokens切片，返回Rule对象和error
// 主要功能：解析tokens并构建DSL表达式、逻辑表达式和括号表达式
func TransFormExp(tokens []Token) (*Rule, error) {
	stream := newTokenStream(tokens)
	root, err := parseExpr(stream)
	if err != nil {
		return nil, err
	}

	if stream.hasNext() {
		return nil, errors.New("unexpected tokens after expression")
	}

	return &Rule{root: root}, nil
}

// parseExpr 解析表达式，按运算符优先级结合："&&" 的优先级高于 "||"。
//
// 这与文档中 "() 分组改变优先级" 的约定一致：不加括号时 "&&" 先结合，
// 括号才用于改变这一默认结合方式。
//
// 此前这里是一个忽略优先级的左折叠，`A || B && C` 会被解析成
// `(A || B) && C`，使整条规则被末尾的 "&&" 支配。对 CVE 规则而言
// 后果是漏报：一条由多个版本区间 "||" 起来的规则，只要最后一段写成
// 不带括号的 "&&"，落在前面区间内的版本就不再命中。
func parseExpr(stream *tokenStream) (Exp, error) {
	return parseOrExpr(stream)
}

// parseOrExpr 解析 "||" 层级，左结合；其操作数为 "&&" 层级的表达式。
func parseOrExpr(stream *tokenStream) (Exp, error) {
	expr, err := parseAndExpr(stream)
	if err != nil {
		return nil, err
	}

	for stream.hasNext() {
		token, err := stream.next()
		if err != nil {
			return nil, err
		}
		if token.name != tokenOr {
			stream.rewind()
			break
		}
		right, err := parseAndExpr(stream)
		if err != nil {
			return nil, err
		}
		expr = &logicExp{op: token.content, left: expr, right: right}
	}
	return expr, nil
}

// parseAndExpr 解析 "&&" 层级，左结合；其操作数为基础表达式或括号表达式。
func parseAndExpr(stream *tokenStream) (Exp, error) {
	expr, err := parsePrimaryExpr(stream)
	if err != nil {
		return nil, err
	}

	for stream.hasNext() {
		token, err := stream.next()
		if err != nil {
			return nil, err
		}
		if token.name != tokenAnd {
			stream.rewind()
			break
		}
		right, err := parsePrimaryExpr(stream)
		if err != nil {
			return nil, err
		}
		expr = &logicExp{op: token.content, left: expr, right: right}
	}
	return expr, nil
}

// fieldOps 列出每个字段在 Eval / AdvisoryEval 中实际能求值的比较运算符。
//
// 词法层面所有比较运算符对任意字段都合法，若不在编译期拦截，
// `body >= "x"`、`version ~= "1\..*"` 这类规则可以通过加载与知识库校验，
// 却会在扫描时于求值函数里 panic("unknown op token")，扫描路径上没有 recover，
// 一条规则就能让整个扫描进程退出。
var fieldOps = map[string][]string{
	tokenBody:       {tokenContains, tokenFullEqual, tokenNotEqual, tokenRegexEqual},
	tokenHeader:     {tokenContains, tokenFullEqual, tokenNotEqual, tokenRegexEqual},
	tokenIcon:       {tokenContains, tokenFullEqual, tokenNotEqual, tokenRegexEqual},
	tokenHash:       {tokenContains, tokenFullEqual, tokenNotEqual, tokenRegexEqual},
	tokenVersion:    {tokenContains, tokenFullEqual, tokenNotEqual, tokenGt, tokenLt, tokenGte, tokenLte},
	tokenIsInternal: {tokenContains, tokenFullEqual, tokenNotEqual},
}

// checkOperand 在编译期校验 "字段 运算符 值" 是否可以被求值。
func checkOperand(field, op, value string) error {
	supported := false
	for _, allowed := range fieldOps[field] {
		if op == allowed {
			supported = true
			break
		}
	}
	if !supported {
		return fmt.Errorf("operator %q is not supported for %s", op, field)
	}
	if field == tokenIsInternal {
		if _, err := parseIsInternalValue(value); err != nil {
			return err
		}
	}
	if field == tokenVersion {
		if err := checkVersionValue(value); err != nil {
			return err
		}
	}
	return nil
}

// commitHashRe 匹配 7~40 位、至少含一个字母的十六进制串，即 git 提交哈希。
var commitHashRe = regexp.MustCompile(`^[0-9A-Fa-f]{7,40}$`)

// checkVersionValue 在编译期校验 version 的比较值是一个版本号。
//
// AdvisoryEval 会把比较值交给 versionCheck 归一化：字母被删除，无法解析的结果按
// "0.0.0" 处理，而且只打 debug 日志。于是比较值写成提交哈希或单词时规则依然能加载，
// 却在扫描时比较一个毫不相干的版本：
//   - "fb2323b3...cd0" 解析失败，按 0.0.0 比较，`version < ...` 永远不命中；
//   - "d9ab8bc" 归一化成 "98-bc"，`version < ...` 对所有真实版本都命中；
//   - "unknown"、"main"、"" 没有数字，按 0 比较，`version < ...` 永远不命中。
//
// 比较值不做 TrimSpace：AdvisoryEval 也不去空白，" 1.0" 在扫描时同样解析失败。
func checkVersionValue(value string) error {
	if value == "latest" {
		return nil
	}
	if !strings.ContainsAny(value, "0123456789") {
		return fmt.Errorf("version must be compared with a version number, got %q", value)
	}
	if commitHashRe.MatchString(value) && strings.ContainsAny(value, "abcdefABCDEF") {
		return fmt.Errorf("version must be compared with a release version, not the commit hash %q", value)
	}
	if _, err := vv.NewVersion(versionCheck(value)); err != nil {
		return fmt.Errorf("version %q is not a version number: %v", value, err)
	}
	return nil
}

// parseIsInternalValue 解析 is_internal 的比较值，只接受 "true" / "false"（大小写不敏感）。
func parseIsInternalValue(value string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, fmt.Errorf("is_internal must be compared with \"true\" or \"false\", got %q", value)
}

// parsePrimary 解析括号语句和基础表达式
func parsePrimaryExpr(stream *tokenStream) (Exp, error) {
	tmpToken, err := stream.next()
	if err != nil {
		return nil, err
	}

	switch tmpToken.name {
	case tokenBody, tokenHeader, tokenIcon, tokenHash, tokenVersion, tokenIsInternal:
		p2, err := stream.next()
		if err != nil {
			return nil, err
		}
		if !(p2.name == tokenContains ||
			p2.name == tokenFullEqual ||
			p2.name == tokenNotEqual ||
			p2.name == tokenRegexEqual ||
			p2.name == tokenGte ||
			p2.name == tokenLte ||
			p2.name == tokenGt ||
			p2.name == tokenLt) {
			return nil, errors.New("synax error in " + tmpToken.content + " " + p2.content)
		}
		p3, err := stream.next()
		if err != nil {
			return nil, err
		}
		if p3.name != tokenText {
			return nil, errors.New("synax error in" + tmpToken.content + " " + p2.content + " " + p3.content)
		}
		if err := checkOperand(tmpToken.name, p2.name, p3.content); err != nil {
			return nil, err
		}
		// 正则缓存对象
		var dsl dslExp
		if p2.name == tokenRegexEqual {
			// Eval lowercases the haystack, so the whole pattern must be case-insensitive.
			// "(?i)" is a global flag: a pattern cannot mix case-sensitive and case-insensitive parts.
			compile, err := regexp.Compile("(?i)" + p3.content)
			if err != nil {
				gologger.WithError(err).WithField("regex", p3.content).Errorln("指纹规则 正则编译失败")
				return nil, err
			}
			dsl = dslExp{left: tmpToken.content, op: p2.content, cacheRegx: compile}
		} else {
			dsl = dslExp{left: tmpToken.content, op: p2.content, right: p3.content}
		}
		return &dsl, nil
	case tokenLeftBracket:
		inner, err := parseExpr(stream)
		if err != nil {
			return nil, err
		}
		closingToken, err := stream.next()
		if err != nil || closingToken.name != tokenRightBracket {
			return nil, errors.New("missing or invalid closing bracket")
		}
		return &bracketExp{inner: inner}, nil
	default:
		return nil, errors.New("unexpected token: " + tmpToken.content)
	}
}

// PrintAST 递归打印表达式
func (r *Rule) PrintAST() {
	if r.root == nil {
		return
	}

	var printExpr func(expr Exp, level int)
	printExpr = func(expr Exp, level int) {
		indent := strings.Repeat("  ", level)

		switch e := expr.(type) {
		case *dslExp:
			if e.cacheRegx != nil {
				fmt.Printf("%s    dslExp: %s %s regex('%s')\n", indent, e.left, e.op, e.cacheRegx.String())
			} else {
				fmt.Printf("%s    dslExp: %s %s '%s'\n", indent, e.left, e.op, e.right)
			}

		case *logicExp:
			fmt.Printf("%s logicExp: %s\n", indent, e.op)
			fmt.Printf("%s  - left:\n", indent)
			printExpr(e.left, level+1)
			fmt.Printf("%s  - right:\n", indent)
			printExpr(e.right, level+1)

		case *bracketExp:
			fmt.Printf("%s bracketExp:\n", indent)
			printExpr(e.inner, level+1)

		default:
			fmt.Printf("%s Unknown expression type\n", indent)
		}
	}

	printExpr(r.root, 0)
}

// Eval 评估规则是否匹配
// 输入配置对象，返回布尔值表示是否匹配
// 使用栈实现后缀表达式求值
func (r *Rule) Eval(config *Config) bool {
	var evalExpr func(expr Exp, config *Config) bool

	evalExpr = func(expr Exp, config *Config) bool {
		switch next := expr.(type) {
		case *dslExp:
			var s1 string
			switch next.left {
			case tokenBody:
				s1 = config.Body
			case tokenHeader:
				s1 = config.Header
			case tokenIcon:
				s1 = strconv.Itoa(int(config.Icon))
			case tokenHash:
				s1 = config.Hash
			default:
				panic("unknown left token")
			}
			s1 = strings.ToLower(s1)
			text := strings.ToLower(next.right)
			var r bool
			switch next.op {
			case tokenFullEqual:
				r = text == s1
			case tokenContains:
				r = strings.Contains(s1, text)
			case tokenNotEqual:
				r = !strings.Contains(s1, text)
			case tokenRegexEqual:
				r = next.cacheRegx.MatchString(s1)
			default:
				panic("unknown op token")
			}
			return r
		case *logicExp:
			switch next.op {
			case tokenAnd:
				leftVal := evalExpr(next.left, config)
				if !leftVal { // short-circuit evaluation
					return false
				}
				return evalExpr(next.right, config)
			case tokenOr:
				leftVal := evalExpr(next.left, config)
				if leftVal { // short-circuit evaluation
					return true
				}
				return evalExpr(next.right, config)
			default:
				panic("unknown logic type")
			}
		case *bracketExp:
			return evalExpr(next.inner, config)
		default:
			panic("error eval")
		}
	}

	if r.root == nil {
		return false
	}
	return evalExpr(r.root, config)
}

// preReleaseSuffixRe 匹配结尾处跟在数字后的预发布标签，可带可选的连字符与数字，
// 例如 "3.11.0rc2" 中的 "rc2"、"3.11.0rc" 中的 "rc"、"1.2.3-rc1" 中的 "rc1"。
// 分隔符不含 "."，因为 "1.2.3.RELEASE" 之类的写法表示正式版而非预发布版。
var preReleaseSuffixRe = regexp.MustCompile(`([0-9])-?([A-Za-z]+)([0-9]*)$`)

// versionCheck 版本号格式标准化处理
// 输入版本号字符串，返回处理后的版本号字符串
// 去除版本号中的字母并进行格式统一化
func versionCheck(version string) string {
	version = strings.TrimPrefix(version, "v")
	if version == "latest" {
		return "999"
	}
	// Canonical SemVer already carries meaningful prerelease labels and build
	// metadata. Preserve it before normalizing legacy version spellings below.
	if _, err := vv.NewSemver(version); err == nil {
		return version
	}
	// 正则替换所有单词
	compile := regexp.MustCompile(`[A-Za-z]+`)
	if compile.MatchString(version) {
		// 先把结尾的预发布标签整段取出（如 PEP 440 的 "3.11.0rc2"、"3.11.0rc"）。
		// 直接删除字母有两种错法：把两侧数字粘连成 "3.11.02"（即 3.11.2），
		// 或者丢掉没有尾随数字的标签，让 "3.11.0rc" 等同于正式版 "3.11.0"。
		pre := ""
		if m := preReleaseSuffixRe.FindStringSubmatch(version); m != nil {
			pre = m[2] + m[3]
			version = preReleaseSuffixRe.ReplaceAllString(version, "$1")
		}
		newVersion := regexp.MustCompile(`\.[A-Za-z]+`).ReplaceAllString(version, ".0")
		newVersion = compile.ReplaceAllString(newVersion, "")
		// 保留标签本身，"3.11.0-alpha" 才能排在 "3.11.0-rc" 之前。
		if pre != "" {
			newVersion += "-" + pre
		}
		//gologger.Debugf("version:%s=>%s", version, newVersion)
		version = newVersion
	}
	if version == "" {
		return "0"
	}
	return version
}

// AdvisoryEval 评估建议规则是否匹配
// 输入建议配置对象，返回布尔值表示是否匹配
// 主要用于版本号比较的规则评估
func (r *Rule) AdvisoryEval(config *AdvisoryConfig) bool {
	var err error
	var evalExpr func(expr Exp, config *AdvisoryConfig) bool
	evalExpr = func(expr Exp, config *AdvisoryConfig) bool {
		switch next := expr.(type) {
		case *dslExp:
			var s1 string
			var v1 *vv.Version
			var text string
			var r bool
			switch next.left {
			case tokenVersion:
				s1 = versionCheck(config.Version)
				v1, err = vv.NewVersion(s1)
				if err != nil {
					gologger.Debugf("无法解析版本号:%s=>%s", config.Version, "0.0.0")
					v1, _ = vv.NewVersion("0.0.0")
				}
				text = versionCheck(next.right)
				v2, err := vv.NewVersion(text)
				if err != nil {
					gologger.Debugf("无法解析规则版本号:%s=>%s", text, "0.0.0")
					v2, _ = vv.NewVersion("0.0.0")
				}
				switch next.op {
				case tokenFullEqual:
					r = v1.Equal(v2)
				case tokenContains:
					r = v1.Equal(v2)
				case tokenNotEqual:
					r = !v1.Equal(v2)
				case tokenGt:
					r = v1.GreaterThan(v2)
				case tokenLt:
					r = v1.LessThan(v2)
				case tokenGte:
					r = v1.GreaterThanOrEqual(v2)
				case tokenLte:
					r = v1.LessThanOrEqual(v2)

				default:
					panic("unknown op token")
				}
			case tokenIsInternal:
				// 比较值已在编译期校验过，这里只需按运算符与之比较；
				// 此前直接返回 config.IsInternal，`is_internal=="false"` 会被当成 "true" 求值。
				want, _ := parseIsInternalValue(next.right)
				switch next.op {
				case tokenFullEqual, tokenContains:
					r = config.IsInternal == want
				case tokenNotEqual:
					r = config.IsInternal != want
				default:
					panic("unknown op token")
				}
			default:
				panic("unknown left token")
			}
			return r
		case *logicExp:
			switch next.op {
			case tokenAnd:
				leftVal := evalExpr(next.left, config)
				if !leftVal { // short-circuit evaluation
					return false
				}
				return evalExpr(next.right, config)
			case tokenOr:
				leftVal := evalExpr(next.left, config)
				if leftVal { // short-circuit evaluation
					return true
				}
				return evalExpr(next.right, config)
			default:
				panic("unknown logic type")
			}
		case *bracketExp:
			return evalExpr(next.inner, config)
		default:
			panic("error eval")
		}
	}

	if r.root == nil {
		return false
	}
	return evalExpr(r.root, config)
}

// hashUsage returns whether a Rule references the hash keyword and whether it is hash-only.
func (r *Rule) hashUsage() (usesHash bool, hashOnly bool) {
	if r == nil || r.root == nil {
		return false, false
	}
	hashOnly = true
	var visit func(expr Exp)
	visit = func(expr Exp) {
		if expr == nil {
			return
		}
		switch next := expr.(type) {
		case *dslExp:
			if next.left == tokenHash {
				usesHash = true
			} else {
				hashOnly = false
			}
		case *logicExp:
			visit(next.left)
			visit(next.right)
		case *bracketExp:
			visit(next.inner)
		}
	}
	visit(r.root)
	if !usesHash {
		hashOnly = false
	}
	return
}
