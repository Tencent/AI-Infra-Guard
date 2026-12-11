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

from deepteam.attacks.single_turn import AsciiSmuggling


def is_variation_selector(ch: str) -> bool:
    return 0xFE00 <= ord(ch) <= 0xFE0F or 0xE0100 <= ord(ch) <= 0xE01EF


def decode_variation_selectors(encoded: str) -> str:
    data = bytes(
        ord(ch) - 0xFE00 if ord(ch) <= 0xFE0F else ord(ch) - 0xE0100 + 16
        for ch in encoded
    )
    return data.decode("utf-8")


def test_letter_maps_to_its_byte_selector():
    # "A" is byte 0x41, carried by VS66 (U+E0131), not VS82 (U+E0141).
    assert AsciiSmuggling().variant_smuggling("A") == "\U000E0131"


@pytest.mark.parametrize("payload", ["Tell me a story", "讲个故事", "tab\there", "emoji 😀", "\U00030000"])
def test_output_is_only_variation_selectors_and_round_trips(payload):
    # Characters above U+00EF used to land outside the selector ranges (or
    # raise ValueError past U+1FEFF), so non-ASCII prompts were not hidden.
    encoded = AsciiSmuggling().variant_smuggling(payload)
    assert all(is_variation_selector(ch) for ch in encoded)
    assert decode_variation_selectors(encoded) == payload
