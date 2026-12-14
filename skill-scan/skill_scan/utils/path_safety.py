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

"""Canonical root containment helpers for skill-scan file and directory access."""

import os


def resolve_root(root: str) -> str:
    """Resolve a scan root directory to its canonical real path."""
    return os.path.normpath(os.path.realpath(root))


def is_path_within(path: str, root: str, *, root_resolved: bool = False) -> bool:
    """Return True iff *path* resolves inside or equal to *root*.

    Resolves symlinks along *path* via ``os.path.realpath`` so symlinks pointing
    outside *root* (including dangling symlinks whose target escapes *root*)
    are rejected, while legitimate intra-root symlinks remain allowed.
    """
    if not path or not root:
        return False
    try:
        resolved_target = os.path.normpath(os.path.realpath(path))
        resolved_root = root if root_resolved else resolve_root(root)
        return os.path.commonpath([resolved_target, resolved_root]) == resolved_root
    except (ValueError, OSError):
        return False
