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

// titleRe matches the first <title> element. (?s) lets the title text span
// lines, since many pages put it on its own line; the closing tag is matched
// on its own, so the text is taken from the capture group rather than by
// searching the match for ">" and "</".
var titleRe = regexp.MustCompile(`(?is)<\s*title\b[^>]*>(.*?)<\s*/\s*title\s*>`)

// titleSpaceRe matches runs of the whitespace a browser collapses in a title.
var titleSpaceRe = regexp.MustCompile(`[ \t\n\f\r]+`)

// ExtractTitle from a response
func ExtractTitle(resp string) (title string) {
	match := titleRe.FindStringSubmatch(resp)
	if match == nil {
		return ""
	}
	// Decode entities first so encoded whitespace such as "&#10;" is collapsed
	// too, matching how a browser builds document.title.
	title = html.UnescapeString(match[1])
	return strings.TrimSpace(titleSpaceRe.ReplaceAllString(title, " "))
}
