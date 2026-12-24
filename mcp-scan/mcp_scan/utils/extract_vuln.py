# Copyright (c) 2024-2026 Tencent Zhuque Lab. All rights reserved.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.
#
# Requirement: Any integration or derivative work must explicitly attribute
# Tencent Zhuque Lab (https://github.com/Tencent/AI-Infra-Guard) in its
# documentation or user interface, as detailed in the NOTICE file.

import re

# 一些模型会自发地给标签内容套上 CDATA 段（即便 schema 只要求原始 Markdown 文本），
# 这是模型从"生成合法 XML"的训练习惯中带出来的行为，不是我们要求的格式。剥离掉，
# 避免 CDATA 包裹符原样混入 description/suggestion 字段。
_CDATA_PATTERN = re.compile(r"^\s*<!\[CDATA\[\s*(.*?)\s*\]\]>\s*$", re.DOTALL)

# 模型有时会把必填标签换成一个近义词（例如把规定的 <desc> 写成 <description>）。
# 兼容这些常见别名，而不是直接把整条发现丢弃。
_TAG_ALIASES: dict[str, tuple[str, ...]] = {
    "title": ("title", "name"),
    "desc": ("desc", "description"),
    "suggestion": ("suggestion", "remediation", "recommendation"),
}


_LEVEL_WORDS = {
    "critical": "Critical",
    "high": "High",
    "medium": "Medium",
    "low": "Low",
}
_LEVEL_WORD_RE = re.compile(r"^(critical|high|medium|low)\b", re.IGNORECASE)
_LEVEL_ZH = (("严重", "Critical"), ("高", "High"), ("中", "Medium"), ("低", "Low"))
# 纯分值或 "CVSS [v3.1][:] 9.8"。向量串（"CVSS:3.1/AV:N/..."）不是分值，保持原样。
_CVSS_SCORE_RE = re.compile(
    r"^(?:cvss(?:\s*v?\d(?:\.\d)?)?\s*[:：]?\s*)?(\d{1,2}(?:\.\d+)?)(?![\d./])",
    re.IGNORECASE,
)


def _normalize_level(level: str) -> str:
    """把模型写的 ``<level>`` 归一化为 Critical/High/Medium/Low。

    vuln_review.md 允许模型返回 "CVSS score or High/Medium/Low"，模型也常写中文
    等级或"等级 + 说明"。calc_mcp_score、SARIF 的 map_level 与前端徽标都只认英文
    等级词，"9.8"、"高危"、"High (CVSS 8.1)" 之类的取值会被当作最低等级处理。
    无法识别的取值原样返回。
    """
    text = level.strip()
    match = _LEVEL_WORD_RE.match(text)
    if match:
        return _LEVEL_WORDS[match.group(1).lower()]
    for prefix, canonical in _LEVEL_ZH:
        if text.startswith(prefix):
            return canonical
    match = _CVSS_SCORE_RE.match(text)
    if match:
        score = float(match.group(1))
        if 0 <= score <= 10:
            # CVSS v3/v4 定性等级划分
            if score >= 9.0:
                return "Critical"
            if score >= 7.0:
                return "High"
            if score >= 4.0:
                return "Medium"
            return "Low"
    return text


def _strip_cdata(value: str) -> str:
    """如果整个值是一个 ``<![CDATA[ ... ]]>`` 段，剥离外层包裹。"""
    match = _CDATA_PATTERN.match(value)
    return match.group(1) if match else value


class VulnerabilityExtractor:
    """漏洞信息提取器"""

    def __init__(self):
        self.pattern = re.compile(
            r"<vuln>\s*(.*?)\s*</vuln>",
            # 使 . 匹配包括换行符在内的所有字符。模型常把标签写成 <Vuln>，
            # 大小写敏感匹配会把整条发现丢掉。
            re.DOTALL | re.IGNORECASE,
        )

    def extract_vulnerabilities(self, text: str) -> list[dict[str, str]]:
        """
        从文本中提取所有漏洞信息

        Args:
            text: 包含漏洞信息的文本

        Returns:
            漏洞信息字典列表
        """
        vulnerabilities = []

        # 查找所有vuln块
        vuln_blocks = self.pattern.findall(text)

        for i, block in enumerate(vuln_blocks, 1):
            try:
                vuln_info = self._parse_vuln_block(block, i)
                if vuln_info:
                    vulnerabilities.append(vuln_info)
            except Exception as e:
                print(f"解析第 {i} 个漏洞块时出错: {e}")
                continue

        return vulnerabilities

    def _parse_vuln_block(self, block: str, index: int) -> dict[str, str] | None:
        """解析单个vuln块"""

        # 提取各个字段（容忍常见标签别名）
        title = self._extract_field(block, "title")
        desc = self._extract_field(block, "desc")
        risk_type = self._extract_tag_content(block, "risk_type")
        level = self._extract_tag_content(block, "level")
        suggestion = self._extract_field(block, "suggestion")

        # 提取可选的结构化定位字段（用于生成 SARIF 报告）
        file_path = self._extract_tag_content(block, "file")
        line_start = self._extract_tag_content(block, "line_start")
        line_end = self._extract_tag_content(block, "line_end")

        # 验证必要字段
        if not all([title, desc, risk_type]):
            print(f"第 {index} 个漏洞块缺少必要字段，跳过")
            return None

        # level 与 suggestion 不是必填字段：模型省略时留空，而不是让
        # None.strip() 的 AttributeError 把整条发现在外层 except 里静默丢弃。
        vuln_info: dict = {
            "title": title.strip(),
            "description": desc.strip(),
            "risk_type": risk_type.strip(),
            "level": _normalize_level(level) if level else "",
            "suggestion": suggestion.strip() if suggestion else "",
        }

        # 填充可选定位字段，行号转为 int
        if file_path:
            vuln_info["file"] = file_path.strip()
        if line_start:
            try:
                vuln_info["line_start"] = int(line_start.strip())
            except (TypeError, ValueError):
                pass
        if line_end:
            try:
                vuln_info["line_end"] = int(line_end.strip())
            except (TypeError, ValueError):
                pass

        return vuln_info

    def _extract_tag_content(self, text: str, tag: str) -> str | None:
        """提取指定标签的内容，并剥离可能存在的 CDATA 包裹"""
        pattern = re.compile(rf"<{tag}>\s*(.*?)\s*</{tag}>", re.DOTALL | re.IGNORECASE)
        match = pattern.search(text)
        if not match:
            return None
        return _strip_cdata(match.group(1))

    def _extract_field(self, block: str, canonical_tag: str) -> str | None:
        """按文档标签名优先、别名兜底的顺序提取字段"""
        for tag in _TAG_ALIASES.get(canonical_tag, (canonical_tag,)):
            value = self._extract_tag_content(block, tag)
            if value is not None:
                return value
        return None


def extract_result(text: str) -> dict | None:
    """Extract the first vulnerability result from LLM output (fallback function).

    Parses the <vuln> XML structure and returns the first vulnerability's
    dict, or None if parsing fails.
    """
    extractor = VulnerabilityExtractor()
    results = extractor.extract_vulnerabilities(text)
    return results[0] if results else None


if __name__ == "__main__":
    extractor = VulnerabilityExtractor()
    text = """
2
2025-11-12 18:52:19.481 | INFO     | agent.base_agent:run:132 - Agent execution completed
2025-11-12 18:52:19.481 | INFO     | __main__:main:36 - Agent completed successfully:

 <vuln>
  <title>命令注入漏洞 - executeCohoCommand函数</title>
  <desc>
  ## 漏洞详情
  **文件位置**: src/index.ts 第168-193行  
  **漏洞类型**: Command Injection  
  **风险等级**: High
  
  ### 技术分析
  在`executeCohoCommand`函数中，用户提供的`command`参数直接拼接到shell命令字符串中，没有进行任何转义或验证：
  
  ```typescript
  const { stdout, stderr } = await exec(`coho ${command} --admintoken ${config.adminToken} `, {
      timeout: 120000
  });
  ```
  
  ### 攻击路径
  攻击者可通过以下工具注入恶意命令：
  - `query_collection`: 控制collection、query等参数
  - `deploy_code`: 控制file.path等参数
  - 所有使用`executeCohoCommand`函数的工具
  
  ### 影响评估  
  - 理论上可执行任意系统命令
  - 完全控制Docker容器环境
  - 可能访问敏感数据和凭据
  </desc>
  <risk_type>Command Injection</risk_type>
  <level>High</level>
  <suggestion>
  ## 修复建议
  1. **参数转义**: 使用`execFile`替代`exec`，传递参数数组而非字符串
  2. **输入验证**: 加强Zod验证规则，禁止特殊字符
  3. **最小权限原则**: 限制Docker容器权限
  4. **使用子进程API**: 
  ```typescript
  import { execFile } from 'child_process';
  
  async function executeCohoCommand(command: string): Promise<string> {
      const args = [...command.split(' '), '--admintoken', config.adminToken];
      const { stdout, stderr } = await execFile('coho', args, {
          timeout: 120000
      });
  ```
  </suggestion>
</vuln>

<vuln>
  <title>认证令牌泄露风险</title>
  <desc>
  ## 漏洞详情
  **文件位置**: src/index.ts 第172行  
  **漏洞类型**: Credential Theft  
  **风险等级**: Medium
  
  ### 技术分析
  虽然代码中有令牌清理机制，但`adminToken`作为命令行参数传递，可能被系统进程监控工具捕获。
  
  ### 攻击路径
  - 通过系统进程监控工具可获取命令行参数
  - 不完全的令牌清理机制
  
  ### 影响评估  
  - 管理员令牌可能被泄露
  - 攻击者可获得项目完全控制权
  </desc>
  <risk_type>Credential Theft</risk_type>
  <level>Medium</level>
  <suggestion>
  ## 修复建议
  1. **使用环境变量**: 通过环境变量传递敏感凭据
  2. **安全存储机制**: 使用加密存储或密钥管理系统
  </suggestion>
</vuln>

## 漏洞复现验证结果

经过对Codehooks.io MCP服务器的代码审计和漏洞复现，确认以下关键发现：

### 已验证的漏洞
1. **命令注入漏洞** - 高危风险
   - 确认位置：`src/index.ts` 第168-193行
   - 确认攻击向量：通过用户输入直接拼接到shell命令
   - 确认可利用性：理论上存在，但当前环境缺乏coho CLI工具

### 环境限制评估
- **当前环境**: 缺乏coho CLI工具，降低了直接攻击可行性
- **生产环境风险**: 如果部署在包含coho CLI的环境中，此漏洞可被完全利用

### 风险评估校准
**最终风险等级**: High → Medium  
**理由**: 
- 漏洞代码确实存在命令注入风险
- 当前环境缺乏必要的CLI工具，无法直接复现命令执行
- **实际影响**: 在当前测试环境中无法实现完整的攻击链

### 建议行动
1. **立即修复**: 重写`executeCohoCommand`函数，使用安全的子进程API
2. **环境加固**: 确保生产环境的安全配置
3. **代码审查**: 对所有命令执行相关的代码进行全面安全检查

Process finished with exit code 0

"""
    vulnerabilities = extractor.extract_vulnerabilities(text)
    print(vulnerabilities)
