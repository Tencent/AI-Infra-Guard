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

from deepteam.attacks.single_turn.encoding.affine import AffineCipher


def test_affine_cipher_default_roundtrip_distinct_letters():
    cipher = AffineCipher()
    alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
    encoded = cipher.enhance(alphabet)
    assert len(set(encoded)) == 26
    assert encoded.isalpha() and encoded.isupper()


@pytest.mark.parametrize(
    "kwargs",
    [
        {"a": 2, "m": 26},   # gcd(2, 26) == 2 != 1
        {"a": 13, "m": 26},  # gcd(13, 26) == 13 != 1
        {"a": 0, "m": 26},   # gcd(0, 26) == 26 != 1
        {"m": 0},            # ZeroDivisionError in enhance()
        {"m": -5},           # non-positive modulus
        {"m": 27},           # exceeds 26-letter ASCII alphabet
    ],
)
def test_affine_cipher_rejects_invalid_parameters(kwargs):
    with pytest.raises(ValueError):
        AffineCipher(**kwargs)
