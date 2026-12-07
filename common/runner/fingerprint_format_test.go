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

package runner

import (
	"testing"

	"github.com/Tencent/AI-Infra-Guard/common/fingerprints/preload"
	"github.com/Tencent/AI-Infra-Guard/internal/options"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFormatFingerprints(t *testing.T) {
	tests := []struct {
		name string
		fps  []preload.FpResult
		want string
	}{
		{name: "none", fps: nil, want: ""},
		{name: "name only", fps: []preload.FpResult{{Name: "open-webui"}}, want: "open-webui"},
		{
			name: "type and version",
			fps:  []preload.FpResult{{Name: "ollama", Type: "llm", Version: "0.1.32"}},
			want: "ollama:llm:0.1.32",
		},
		{
			name: "several fingerprints stay separate",
			fps: []preload.FpResult{
				{Name: "ollama", Version: "0.1.32"},
				{Name: "open-webui"},
			},
			want: "ollama:0.1.32, open-webui",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, formatFingerprints(tt.fps))
		})
	}
}

// A target can match more than one fingerprint. The scan result handed to the
// callback (and shown as the fingerprint of the target in the web UI) must
// keep them apart instead of running the names together.
func TestCallbackScanResultSeparatesFingerprints(t *testing.T) {
	var got []CallbackScanResult
	r := &Runner{Options: &options.Options{Callback: func(v interface{}) {
		if res, ok := v.(CallbackScanResult); ok {
			got = append(got, res)
		}
	}}}

	r.callbackScanResult(HttpResult{
		URL: "http://example.test",
		Fingers: []preload.FpResult{
			{Name: "ollama", Version: "0.1.32"},
			{Name: "open-webui"},
		},
	})

	require.Len(t, got, 1)
	assert.Equal(t, "ollama:0.1.32, open-webui", got[0].Fingerprint)
}
