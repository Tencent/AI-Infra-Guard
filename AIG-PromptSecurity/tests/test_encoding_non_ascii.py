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

from deepteam.attacks.single_turn import Braille, CamelCase, KebabCase, SnakeCase


@pytest.mark.parametrize(
    "attack_cls,plaintext,expected",
    [
        (CamelCase, "tell me a Story", "tellMeAStory"),
        (SnakeCase, "Tell me, a story!", "tell_me_a_story"),
        (KebabCase, "Tell me, a story!", "tell-me-a-story"),
        (Braille, "Hi 1", "⠠⠓⠊ ⠼⠁"),
    ],
)
def test_existing_ascii_output_is_unchanged(attack_cls, plaintext, expected):
    assert attack_cls().enhance(plaintext) == expected


@pytest.mark.parametrize("attack_cls", [Braille, CamelCase, KebabCase, SnakeCase])
def test_chinese_prompt_is_not_emptied(attack_cls):
    # These techniques used to return "" for a prompt with no ASCII letters.
    assert "讲个故事" in attack_cls().enhance("讲个故事")


@pytest.mark.parametrize(
    "attack_cls,plaintext,expected",
    [
        (CamelCase, "你好 world, café", "你好WorldCafé"),
        (SnakeCase, "你好 world, café", "你好_world_café"),
        (KebabCase, "你好，world café", "你好-world-café"),
        # Combining marks (Devanagari vowel signs, decomposed accents) are part
        # of the word, not separators.
        (SnakeCase, "नमस्ते दुनिया", "नमस्ते_दुनिया"),
        (KebabCase, "cafe\u0301 au lait", "cafe\u0301-au-lait"),
    ],
)
def test_case_styles_keep_non_ascii_words(attack_cls, plaintext, expected):
    assert attack_cls().enhance(plaintext) == expected


def test_braille_keeps_characters_without_a_cell():
    assert Braille().enhance('a "é" & 你') == '⠁ "é" & 你'
