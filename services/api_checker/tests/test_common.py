import unittest
from unittest.mock import patch

from services.api_checker.algorithms import common


class CallApiForNumberAnthropicTests(unittest.TestCase):
    def test_anthropic_extracts_text_block_after_thinking_block(self):
        captured = {}

        def fake_post(url, headers, body):
            captured["url"] = url
            captured["body"] = body
            return 200, {
                "content": [
                    {"type": "thinking", "thinking": "Choosing a random number..."},
                    {"type": "text", "text": " 42\n"},
                ]
            }

        with patch.object(common, "http_post_json", side_effect=fake_post):
            result = common._call_api_for_number(
                "anthropic", "https://api.anthropic.com/v1", "test-key", "claude-sonnet-5"
            )

        self.assertEqual("42", result)
        self.assertGreaterEqual(captured["body"]["max_tokens"], 1024)
        self.assertNotIn("thinking", captured["body"])
        self.assertNotIn("temperature", captured["body"])

    def test_anthropic_returns_none_when_only_thinking_block_present(self):
        with patch.object(
            common,
            "http_post_json",
            return_value=(200, {"content": [{"type": "thinking", "thinking": "..."}]}),
        ):
            result = common._call_api_for_number(
                "anthropic", "https://api.anthropic.com/v1", "test-key", "claude-sonnet-5"
            )

        self.assertIsNone(result)

    def test_anthropic_plain_text_block_still_works(self):
        with patch.object(
            common,
            "http_post_json",
            return_value=(200, {"content": [{"type": "text", "text": "123"}]}),
        ):
            result = common._call_api_for_number(
                "anthropic", "https://api.anthropic.com/v1", "test-key", "claude-sonnet-4"
            )

        self.assertEqual("123", result)


if __name__ == "__main__":
    unittest.main()
