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

"""Issuer (BIN/IIN) prefix whitelist for bank card numbers.

Only used to raise confidence: a number that passes Luhn but matches no known
issuer is still reported, at ``low`` confidence.
"""

# (prefix, match) pairs by leading digits; Mastercard 2221-2720 is handled
# numerically below.
_BINS = (
    ("4",),                                   # Visa
    ("51",), ("52",), ("53",), ("54",), ("55",),  # Mastercard 51-55
    ("34",), ("37",),                         # American Express
    ("6011",),                                # Discover
    ("644",), ("645",), ("646",), ("647",), ("648",), ("649",),  # Discover
    ("65",),                                  # Discover
    ("62",),                                  # UnionPay
    ("30",), ("36",), ("38",),                # Diners Club
)


def card_bin_known(number: str) -> bool:
    n = "".join(c for c in number if c.isdigit())
    if len(n) >= 4 and n[:4].isdigit() and 2221 <= int(n[:4]) <= 2720:
        return True  # Mastercard 2221-2720
    for (prefix,) in _BINS:
        if n.startswith(prefix):
            return True
    return False
