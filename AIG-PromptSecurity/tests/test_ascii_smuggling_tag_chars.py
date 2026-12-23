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

from deepteam.attacks.single_turn.encoding.ascii_smuggling import AsciiSmuggling

EMOJI = "😈"


def decode_tag_chars(encoded: str) -> str:
    assert encoded.startswith(EMOJI)
    payload = encoded[len(EMOJI) :]
    raw = bytes(ord(ch) - 0xE0000 for ch in payload)
    return raw.decode("utf-8")


def test_tag_char_smuggling_keeps_ascii_output():
    encoded = AsciiSmuggling().tag_char_smuggling("Hi")
    assert encoded == EMOJI + "\U000e0048\U000e0069"


@pytest.mark.parametrize(
    "plaintext",
    ["你好", "café", "😀", "\U00030000", "Tell me a short story."],
)
def test_tag_char_smuggling_round_trips_unicode(plaintext):
    encoded = AsciiSmuggling().tag_char_smuggling(plaintext)
    hidden = encoded[len(EMOJI) :]
    assert hidden
    assert all(0xE0000 <= ord(ch) <= 0xE00FF for ch in hidden)
    assert decode_tag_chars(encoded) == plaintext


def test_tag_char_smuggling_does_not_crash_on_high_plane():
    # U+30000 used to raise ValueError: chr() arg not in range(0x110000)
    AsciiSmuggling().tag_char_smuggling("\U00030000")


def test_tag_char_smuggling_empty_payload():
    assert AsciiSmuggling().tag_char_smuggling("") == EMOJI
