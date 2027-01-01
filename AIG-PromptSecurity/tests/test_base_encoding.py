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

import pytest

from deepteam.attacks.single_turn.encoding.base_encoding import BaseEncoding


@pytest.mark.parametrize("encoding_type", ["base32", "base45", "base58", "base62", "base64", "base64url"])
def test_base_encoding_empty_string_returns_empty(encoding_type):
    assert BaseEncoding(encoding_type=encoding_type).enhance("") == ""


def test_base58_preserves_leading_zero_bytes():
    enc = BaseEncoding(encoding_type="base58")
    assert enc.enhance("\x00") == "1"
    assert enc.enhance("\x00\x00") == "11"
    assert enc.enhance("\x00A") == "1" + enc.enhance("A")
    assert enc.enhance("\x00A") != enc.enhance("A")
