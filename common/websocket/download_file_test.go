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
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type downloadTestFixture struct {
	tm        *TaskManager
	baseRoot  string
	uploadDir string
}

func setupDownloadFixture(t *testing.T) downloadTestFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)

	baseRoot := t.TempDir()
	uploadDir := filepath.Join(baseRoot, "uploads")
	siblingDir := filepath.Join(baseRoot, "uploads-secret")
	outsideDir := filepath.Join(baseRoot, "outside")
	subDir := filepath.Join(uploadDir, "sub")

	require.NoError(t, os.MkdirAll(subDir, 0755))
	require.NoError(t, os.MkdirAll(siblingDir, 0755))
	require.NoError(t, os.MkdirAll(outsideDir, 0755))

	// Legitimate files inside UploadDir
	require.NoError(t, os.WriteFile(filepath.Join(uploadDir, "report.txt"), []byte("VALID_REPORT_CONTENT"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(subDir, "nested.json"), []byte(`{"ok":true}`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(uploadDir, "..notes.txt"), []byte("DOTDOT_PREFIX_FILE"), 0644))

	// Files outside UploadDir (sibling prefix collision + general outside)
	require.NoError(t, os.WriteFile(filepath.Join(siblingDir, "secret.txt"), []byte("SIBLING_SECRET_CANARY"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(baseRoot, "uploads.env"), []byte("SIBLING_ENV_CANARY"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(outsideDir, "host_secret.txt"), []byte("OUTSIDE_HOST_CANARY"), 0644))

	tm := &TaskManager{
		fileConfig: &FileUploadConfig{
			UploadDir: uploadDir,
		},
	}

	return downloadTestFixture{
		tm:        tm,
		baseRoot:  baseRoot,
		uploadDir: uploadDir,
	}
}

func invokeDownloadFile(tm *TaskManager, fileURL string) (*httptest.ResponseRecorder, error) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/app/tasks/sess-1/downloadFile", nil)
	err := tm.DownloadFile("sess-1", fileURL, "public_user", c, "trace-test")
	return rec, err
}

func TestDownloadFile_BlocksSiblingPrefixCollision(t *testing.T) {
	fx := setupDownloadFixture(t)

	cases := []struct {
		name    string
		fileURL string
		canary  string
	}{
		{
			name:    "sibling directory sharing UploadDir prefix",
			fileURL: "../uploads-secret/secret.txt",
			canary:  "SIBLING_SECRET_CANARY",
		},
		{
			name:    "leading slash sibling directory sharing prefix",
			fileURL: "/../uploads-secret/secret.txt",
			canary:  "SIBLING_SECRET_CANARY",
		},
		{
			name:    "sibling file sharing UploadDir prefix",
			fileURL: "../uploads.env",
			canary:  "SIBLING_ENV_CANARY",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, err := invokeDownloadFile(fx.tm, tc.fileURL)
			require.Error(t, err)
			require.Equal(t, "文件路径不合法", err.Error())
			require.NotContains(t, rec.Body.String(), tc.canary)
			require.Empty(t, rec.Header().Get("Content-Disposition"))
		})
	}
}

func TestDownloadFile_BlocksParentTraversal(t *testing.T) {
	fx := setupDownloadFixture(t)

	for _, fileURL := range []string{"../outside/host_secret.txt", "/../../etc/passwd", "sub/../../outside/host_secret.txt"} {
		rec, err := invokeDownloadFile(fx.tm, fileURL)
		require.Error(t, err, "expected traversal to fail for %q", fileURL)
		require.Equal(t, "文件路径不合法", err.Error())
		require.NotContains(t, rec.Body.String(), "OUTSIDE_HOST_CANARY")
		require.Empty(t, rec.Header().Get("Content-Disposition"))
	}
}

func TestDownloadFile_BlocksEscapingSymlinks(t *testing.T) {
	fx := setupDownloadFixture(t)

	outsideFile := filepath.Join(fx.baseRoot, "outside", "host_secret.txt")
	outsideDir := filepath.Join(fx.baseRoot, "outside")
	fileLink := filepath.Join(fx.uploadDir, "escape.txt")
	dirLink := filepath.Join(fx.uploadDir, "escape_dir")

	if err := os.Symlink(outsideFile, fileLink); err != nil {
		t.Skipf("symlinks unsupported in this environment: %v", err)
	}
	require.NoError(t, os.Symlink(outsideDir, dirLink))

	for _, fileURL := range []string{"escape.txt", "escape_dir/host_secret.txt"} {
		rec, err := invokeDownloadFile(fx.tm, fileURL)
		require.Error(t, err, "expected escaping symlink to fail for %q", fileURL)
		require.Equal(t, "文件路径不合法", err.Error())
		require.NotContains(t, rec.Body.String(), "OUTSIDE_HOST_CANARY")
		require.Empty(t, rec.Header().Get("Content-Disposition"))
	}
}

func TestDownloadFile_BlocksDirectoryAndRootPaths(t *testing.T) {
	fx := setupDownloadFixture(t)

	for _, fileURL := range []string{"", "/", ".", "./", "sub"} {
		rec, err := invokeDownloadFile(fx.tm, fileURL)
		require.Error(t, err, "expected directory path %q to be rejected", fileURL)
		require.Equal(t, "文件路径不合法", err.Error())
		require.Empty(t, rec.Header().Get("Content-Disposition"))
	}
}

func TestDownloadFile_AllowsValidFilesAndIntraRootSymlink(t *testing.T) {
	fx := setupDownloadFixture(t)

	aliasLink := filepath.Join(fx.uploadDir, "alias.txt")
	if err := os.Symlink(filepath.Join(fx.uploadDir, "report.txt"), aliasLink); err != nil {
		t.Skipf("symlinks unsupported in this environment: %v", err)
	}

	cases := []struct {
		fileURL string
		want    string
	}{
		{fileURL: "report.txt", want: "VALID_REPORT_CONTENT"},
		{fileURL: "/report.txt", want: "VALID_REPORT_CONTENT"},
		{fileURL: "sub/nested.json", want: `{"ok":true}`},
		{fileURL: "..notes.txt", want: "DOTDOT_PREFIX_FILE"},
		{fileURL: "alias.txt", want: "VALID_REPORT_CONTENT"},
	}

	for _, tc := range cases {
		rec, err := invokeDownloadFile(fx.tm, tc.fileURL)
		require.NoError(t, err, "expected valid download for %q", tc.fileURL)
		require.Equal(t, tc.want, rec.Body.String())
		require.NotEmpty(t, rec.Header().Get("Content-Disposition"))
	}
}

func TestDownloadFile_RelativeUploadDir(t *testing.T) {
	fx := setupDownloadFixture(t)
	origWD, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(fx.baseRoot))
	t.Cleanup(func() {
		_ = os.Chdir(origWD)
	})

	tm := &TaskManager{
		fileConfig: &FileUploadConfig{
			UploadDir: "./uploads",
		},
	}

	rec, err := invokeDownloadFile(tm, "report.txt")
	require.NoError(t, err)
	require.Equal(t, "VALID_REPORT_CONTENT", rec.Body.String())

	recEsc, errEsc := invokeDownloadFile(tm, "../uploads-secret/secret.txt")
	require.Error(t, errEsc)
	require.Equal(t, "文件路径不合法", errEsc.Error())
	require.NotContains(t, recEsc.Body.String(), "SIBLING_SECRET_CANARY")
}

func TestDownloadFile_MissingFileReturnsNotFoundError(t *testing.T) {
	fx := setupDownloadFixture(t)

	_, err := invokeDownloadFile(fx.tm, "does-not-exist.txt")
	require.Error(t, err)
	require.Equal(t, "文件不存在", err.Error())

	// Also verify when UploadDir itself does not exist yet
	tmMissingRoot := &TaskManager{
		fileConfig: &FileUploadConfig{
			UploadDir: filepath.Join(fx.baseRoot, "nonexistent-uploads"),
		},
	}
	_, errMissingRoot := invokeDownloadFile(tmMissingRoot, "report.txt")
	require.Error(t, errMissingRoot)
	require.Equal(t, "文件不存在", errMissingRoot.Error())

	// Traversal must still return "文件路径不合法" even when UploadDir does not exist yet
	_, errTraversal := invokeDownloadFile(tmMissingRoot, "../uploads-secret/secret.txt")
	require.Error(t, errTraversal)
	require.Equal(t, "文件路径不合法", errTraversal.Error())
}

func TestHandleDownloadFile_EndToEnd(t *testing.T) {
	fx := setupDownloadFixture(t)

	escapeLink := filepath.Join(fx.uploadDir, "escape.txt")
	if err := os.Symlink(filepath.Join(fx.baseRoot, "outside", "host_secret.txt"), escapeLink); err != nil {
		t.Skipf("symlinks unsupported in this environment: %v", err)
	}

	router := gin.New()
	router.POST("/api/v1/app/tasks/:sessionId/downloadFile", func(c *gin.Context) {
		c.Set("username", "public_user")
		HandleDownloadFile(c, fx.tm)
	})

	postDownload := func(fileURL string) *httptest.ResponseRecorder {
		payload, _ := json.Marshal(map[string]string{"fileUrl": fileURL})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/app/tasks/sess-1/downloadFile", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	okRec := postDownload("report.txt")
	require.Equal(t, http.StatusOK, okRec.Code)
	require.Equal(t, "VALID_REPORT_CONTENT", okRec.Body.String())

	notFoundRec := postDownload("missing.txt")
	require.Equal(t, http.StatusNotFound, notFoundRec.Code)

	prefixRec := postDownload("../uploads-secret/secret.txt")
	require.NotEqual(t, http.StatusOK, prefixRec.Code)
	require.NotContains(t, prefixRec.Body.String(), "SIBLING_SECRET_CANARY")

	symlinkRec := postDownload("escape.txt")
	require.NotEqual(t, http.StatusOK, symlinkRec.Code)
	require.NotContains(t, symlinkRec.Body.String(), "OUTSIDE_HOST_CANARY")
}
