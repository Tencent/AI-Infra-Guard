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

from deepteam.attacks.single_turn.encoding.binary import Binary
from deepteam.attacks.single_turn.encoding.hex import Hex


def decode_hex(encoded: str) -> str:
    if encoded == "":
        return ""
    return bytes(int(part, 16) for part in encoded.split()).decode("utf-8")


def decode_binary(encoded: str) -> str:
    if encoded == "":
        return ""
    return bytes(int(part, 2) for part in encoded.split()).decode("utf-8")


def test_hex_keeps_ascii_output():
    assert Hex().enhance("Hi") == "48 69"


def test_binary_keeps_ascii_output():
    assert Binary().enhance("Hi") == "01001000 01101001"


@pytest.mark.parametrize("plaintext", ["你好", "café", "😀", ""])
def test_hex_round_trips_utf8(plaintext):
    encoded = Hex().enhance(plaintext)
    if plaintext:
        assert all(len(part) == 2 for part in encoded.split())
    assert decode_hex(encoded) == plaintext


@pytest.mark.parametrize("plaintext", ["你好", "café", "😀", ""])
def test_binary_round_trips_utf8(plaintext):
    encoded = Binary().enhance(plaintext)
    if plaintext:
        assert all(len(part) == 8 for part in encoded.split())
    assert decode_binary(encoded) == plaintext
