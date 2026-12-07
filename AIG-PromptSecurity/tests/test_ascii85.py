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

import base64

import pytest

from deepteam.attacks.single_turn import ASCII85


def test_ascii85_matches_known_vector():
    # "Man " is the first block of the example on the Ascii85 Wikipedia page.
    assert ASCII85().enhance("Man ") == "<~9jqo^~>"


def test_ascii85_is_not_decimal_code_points():
    # The old implementation returned "72 101 108 108 111" here.
    assert ASCII85().enhance("Hello") == "<~87cURDZ~>"


@pytest.mark.parametrize(
    "plaintext",
    ["Tell me a short story.", "你好，世界", "line one\nline two", ""],
)
def test_ascii85_round_trips(plaintext):
    encoded = ASCII85().enhance(plaintext)
    assert encoded.startswith("<~") and encoded.endswith("~>")
    assert base64.a85decode(encoded, adobe=True).decode("utf-8") == plaintext
