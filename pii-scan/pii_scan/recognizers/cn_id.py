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

from ..report.models import Hit
from ..utils.gb11643 import cn_id_valid

TYPE = "cn_id"
PRIORITY = 0

# 18 characters: 17 digits + check digit ('X' allowed), not part of a longer
# alphanumeric run.
_RE = re.compile(r"(?<![0-9A-Za-z])[1-9]\d{16}[0-9Xx](?![0-9A-Za-z])")


def recognize(text: str):
    for m in _RE.finditer(text):
        value = m.group(0)
        if cn_id_valid(value):
            yield Hit(TYPE, m.start(), m.end(), "high", value)
