// Copyright (c) 2024-2026 Tencent Zhuque Lab. All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// Requirement: Any integration or derivative work must explicitly attribute
// Tencent Zhuque Lab (https://github.com/Tencent/AI-Infra-Guard) in its
// documentation or user interface, as detailed in the NOTICE file.

// Package httpx title
package httpx

import (
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

// titleSpaceRe matches runs of the whitespace a browser collapses in a title.
var titleSpaceRe = regexp.MustCompile(`[ \t\n\f\r]+`)

// ExtractTitle from a response.
//
// The HTML tokenizer is used instead of a regular expression so that a
// title-looking string inside a comment, a script or a style block is not
// mistaken for the document title, and so that a ">" inside a quoted
// attribute value does not end the start tag early. Fingerprint rules match
// on this title, so a fake title planted in a comment or script would
// otherwise be enough to spoof or hide a fingerprint.
func ExtractTitle(resp string) string {
	tokenizer := html.NewTokenizer(strings.NewReader(resp))
	for {
		tokenType := tokenizer.Next()
		switch tokenType {
		case html.ErrorToken:
			return ""
		case html.StartTagToken:
			name, _ := tokenizer.TagName()
			if string(name) != "title" {
				continue
			}
			var text strings.Builder
			for {
				tokenType = tokenizer.Next()
				if tokenType == html.TextToken {
					// Text returns entity-decoded text, so encoded
					// whitespace such as "&#10;" is collapsed below too,
					// matching how a browser builds document.title.
					text.Write(tokenizer.Text())
					continue
				}
				break
			}
			return strings.TrimSpace(titleSpaceRe.ReplaceAllString(text.String(), " "))
		}
	}
}
