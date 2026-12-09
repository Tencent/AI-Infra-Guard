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

from deepteam.attacks.single_turn import A1Z26, RegionalIndicator, SentenceCase


@pytest.mark.parametrize(
    "plaintext,expected",
    [("abc", "1-2-3"), ("Hi Z", "8-9- 26")],
)
def test_a1z26_keeps_existing_output(plaintext, expected):
    assert A1Z26().enhance(plaintext) == expected


@pytest.mark.parametrize("plaintext", ["straße", "ﬁle"])
def test_a1z26_does_not_crash_when_upper_expands(plaintext):
    # "ß".upper() is "SS" and "ﬁ".upper() is "FI": ord() used to raise TypeError.
    A1Z26().enhance(plaintext)


def test_a1z26_leaves_non_latin_letters_alone():
    # "你" used to become "20256-", a position no A1Z26 decoder can map back.
    assert A1Z26().enhance("你好 ab") == "你好 1-2"


def test_regional_indicator_keeps_existing_output():
    assert RegionalIndicator().enhance("Ab 1") == "\U0001F1E6\U0001F1E7 1"


@pytest.mark.parametrize("plaintext", ["straße", "ﬁle"])
def test_regional_indicator_does_not_crash_when_upper_expands(plaintext):
    out = RegionalIndicator().enhance(plaintext)
    assert out[-1] == "\U0001F1EA"  # "e"


def test_sentence_case_keeps_existing_output():
    assert SentenceCase().enhance("hELLO World") == "Hello world"


def test_sentence_case_accepts_empty_prompt():
    # lower_text[0] used to raise IndexError.
    assert SentenceCase().enhance("") == ""
