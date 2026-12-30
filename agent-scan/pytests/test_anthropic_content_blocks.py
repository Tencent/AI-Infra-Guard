import pytest

from agent_scan.core.agent_adapter.adapter import AIProviderClient

THINKING = {"type": "thinking", "thinking": "", "signature": "sig"}
TEXT = {"type": "text", "text": "Hello"}


@pytest.mark.parametrize(
    "content, expected",
    [
        ([THINKING, TEXT], "Hello"),
        ([{"type": "redacted_thinking", "data": "x"}, TEXT], "Hello"),
        ([THINKING], ""),
        ([TEXT], "Hello"),
    ],
)
def test_extract_output_skips_thinking_blocks(content, expected):
    client = object.__new__(AIProviderClient)

    assert client._extract_output({"content": content}, "content[0].text") == expected
