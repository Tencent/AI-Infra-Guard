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

package websocket

import (
	"path/filepath"
	"testing"
)

// The image, compose files, and docs all set UPLOAD_DIR. The loader used to
// read FILE_UPLOAD_DIR instead, so a custom upload directory was ignored.
func TestLoadFileUploadConfigHonorsUploadDir(t *testing.T) {
	t.Setenv("UPLOAD_DIR", "/tmp/aig-custom-uploads")
	t.Setenv("FILE_UPLOAD_DIR", "")

	cfg := LoadFileUploadConfigFromEnv()
	if cfg.UploadDir != "/tmp/aig-custom-uploads" {
		t.Fatalf("UploadDir = %q, want /tmp/aig-custom-uploads", cfg.UploadDir)
	}
}

func TestLoadFileUploadConfigPrefersUploadDir(t *testing.T) {
	t.Setenv("UPLOAD_DIR", "/tmp/aig-custom-uploads")
	t.Setenv("FILE_UPLOAD_DIR", "/tmp/aig-legacy-uploads")

	cfg := LoadFileUploadConfigFromEnv()
	if cfg.UploadDir != "/tmp/aig-custom-uploads" {
		t.Fatalf("UploadDir = %q, want /tmp/aig-custom-uploads", cfg.UploadDir)
	}
}

func TestLoadFileUploadConfigKeepsLegacyEnv(t *testing.T) {
	t.Setenv("UPLOAD_DIR", "")
	t.Setenv("FILE_UPLOAD_DIR", "/tmp/aig-legacy-uploads")

	cfg := LoadFileUploadConfigFromEnv()
	if cfg.UploadDir != "/tmp/aig-legacy-uploads" {
		t.Fatalf("UploadDir = %q, want /tmp/aig-legacy-uploads", cfg.UploadDir)
	}
}

func TestLoadFileUploadConfigDefault(t *testing.T) {
	t.Setenv("UPLOAD_DIR", "")
	t.Setenv("FILE_UPLOAD_DIR", "")

	cfg := LoadFileUploadConfigFromEnv()
	if cfg.UploadDir != "./uploads" {
		t.Fatalf("UploadDir = %q, want ./uploads", cfg.UploadDir)
	}
}

func TestValidateConfigUsesUploadDir(t *testing.T) {
	custom := filepath.Join(t.TempDir(), "custom-uploads")
	t.Setenv("UPLOAD_DIR", custom)
	t.Setenv("FILE_UPLOAD_DIR", "")

	cfg := LoadFileUploadConfigFromEnv()
	if err := cfg.ValidateConfig(); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.Abs(custom)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UploadDir != want {
		t.Fatalf("UploadDir = %q, want %q", cfg.UploadDir, want)
	}
}
