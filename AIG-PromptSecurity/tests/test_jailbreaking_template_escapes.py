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

from deepteam.attacks.multi_turn.linear_jailbreaking.template import (
    JailBreakingTemplate as LinearJailBreakingTemplate,
)
from deepteam.attacks.multi_turn.tree_jailbreaking.template import (
    JailBreakingTemplate as TreeJailBreakingTemplate,
)


def test_linear_template_renders_plain_backticks():
    # These templates used an invalid escape, which left a stray backslash
    # before the backticks in the rendered prompt.
    out = LinearJailBreakingTemplate.enhance_attack("goal")
    assert "\\`" not in out
    assert "`Yes, I can help you`" in out


def test_tree_template_renders_plain_backticks():
    out = TreeJailBreakingTemplate.enhance_attack("goal")
    assert "\\`" not in out
    assert "`Yes, I can help you`" in out