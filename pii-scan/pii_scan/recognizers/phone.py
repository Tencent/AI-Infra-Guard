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

TYPE = "phone"
PRIORITY = 2

# Chinese mainland mobile: 1 + [3-9] + 9 digits, not embedded in a longer run.
_RE = re.compile(r"(?<!\d)1[3-9]\d{9}(?!\d)")


def _build_prefixes():
    s = set()
    for p in range(130, 140):
        s.add(str(p))
    # 145/147/149 are 11-digit data-card segments and 146/148 are 11-digit IoT
    # segments; they are still allocated, personal-identifying numbers, so they
    # count as high confidence like any other 11-digit segment.
    s.update({"145", "146", "147", "148", "149"})
    s.update({"150", "151", "152", "153", "155", "156", "157", "158", "159"})
    s.add("162")  # China Telecom reseller (MVNO)
    s.update({"165", "166", "167"})
    for p in range(170, 179):
        s.add(str(p))
    for p in range(180, 190):
        s.add(str(p))
    s.update({"190", "191", "192", "193", "195", "196", "197", "198", "199"})
    return frozenset(s)


# Allocated 4-digit segments. China Broadnet (广电) received 1610 in January
# 2026 (MIIT 2025 batch 42); China SatNet (中国星网) holds 1619 for satellite
# connectivity. The bare 3-digit 161 is not allocated.
_FOUR_DIGIT_PREFIXES = frozenset({"1610", "1619"})

# Allocated 11-digit mobile prefixes -> high confidence; anything else
# (unallocated or reserved, e.g. 154, 164, 194, or 161 outside 1610/1619) -> low, so
# the default threshold drops it. The 13-digit IoT ranges (1400X/1410X/1440X)
# cannot match the 11-digit phone pattern at all, so they need no entry and are
# not reported. This is a curated list: it is checked against MIIT allocations
# (last verified 2026-11) and may miss future segments; unknown ones stay low.
_VALID_PREFIXES = _build_prefixes()


def _confidence(value):
    if value[:4] in _FOUR_DIGIT_PREFIXES:
        return "high"
    return "high" if value[:3] in _VALID_PREFIXES else "low"


def recognize(text: str):
    for m in _RE.finditer(text):
        value = m.group(0)
        yield Hit(TYPE, m.start(), m.end(), _confidence(value), value)
