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

from deepteam.attacks.single_turn.encoding.roman_numerals import RomanNumerals


@pytest.mark.parametrize(
    "text,expected",
    [
        ("I have 3 apples", "I have III apples"),
        ("Chapter 14, verse 9.", "Chapter XIV, verse IX."),
        ("1999 and 2024", "MCMXCIX and MMXXIV"),
    ],
)
def test_integers_become_numerals(text, expected):
    assert RomanNumerals().enhance(text) == expected


@pytest.mark.parametrize(
    "text",
    ["Pi is 3.14", "It costs 1,000 dollars", "Version 4.1.10", "0.5 mg"],
)
def test_decimals_and_grouped_numbers_are_not_split(text):
    # These used to become "III.XIV", "I,0", "IV.I.X" and "0.V".
    assert RomanNumerals().enhance(text) == text


@pytest.mark.parametrize("text", ["Agent 007 has 000 left", "Code 0", "In 5000 years"])
def test_out_of_range_numbers_keep_their_digits(text):
    expected = text.replace("007", "VII")
    assert RomanNumerals().enhance(text) == expected
