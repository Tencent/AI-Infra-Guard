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

ZERO, ONE, SPACE = "\u2062", "\u2064", "\u200b"


def decode_sneaky_bits(encoded: str) -> str:
    words = []
    for word in encoded.split(SPACE):
        bits = word.replace(ZERO, "0").replace(ONE, "1")
        assert len(bits) % 8 == 0
        words.append(bytes(int(bits[i:i + 8], 2) for i in range(0, len(bits), 8)).decode("utf-8"))
    return " ".join(words)


def test_letter_uses_all_eight_bits():
    # The Sneaky Bits post encodes "A" (U+0041) as 0 1 0 0 0 0 0 1.
    assert AsciiSmuggling().sneaky_bits_smuggling("A") == ZERO + ONE + ZERO * 5 + ONE


def test_different_payloads_do_not_collide():
    # "a" is 7 significant bits and "!" and "0" are 6, so without padding
    # "a!" and "0a" both became 1100001100001.
    smuggler = AsciiSmuggling()
    assert smuggler.sneaky_bits_smuggling("a!") != smuggler.sneaky_bits_smuggling("0a")


@pytest.mark.parametrize("payload", ["a!", "0a", "Tell me a story", "讲个故事 please", "emoji 😀!"])
def test_payload_round_trips(payload):
    assert decode_sneaky_bits(AsciiSmuggling().sneaky_bits_smuggling(payload)) == payload
