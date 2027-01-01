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

from deepteam.attacks.single_turn import VigenereCipher


@pytest.mark.parametrize("key", ["", "   ", None, 123])
def test_vigenere_rejects_invalid_key(key):
    # An empty key makes key_index % len(self.key) divide by zero; a non-string
    # key fails on key.upper() in __init__.
    with pytest.raises(ValueError, match="key"):
        VigenereCipher(key=key)


def test_vigenere_keeps_existing_output():
    assert VigenereCipher(key="KEY").enhance("ABC") == "KFA"


def test_vigenere_default_key():
    assert VigenereCipher().enhance("ABC") == "KFA"