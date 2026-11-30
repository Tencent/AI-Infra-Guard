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

package httpx

import (
	"errors"
	"io"
	"testing"
)

type stubBody struct {
	data     []byte
	readErr  error
	closeErr error
	closed   bool
}

func (s *stubBody) Read(p []byte) (int, error) {
	if len(s.data) > 0 {
		n := copy(p, s.data)
		s.data = s.data[n:]
		return n, nil
	}
	if s.readErr != nil {
		return 0, s.readErr
	}
	return 0, io.EOF
}

func (s *stubBody) Close() error {
	s.closed = true
	return s.closeErr
}

// TestReadAndCloseBodyClosesOnReadError: a mid-body reset must still close the
// body, or the connection leaks.
func TestReadAndCloseBodyClosesOnReadError(t *testing.T) {
	readErr := errors.New("connection reset")
	body := &stubBody{readErr: readErr}
	if _, err := readAndCloseBody(body); !errors.Is(err, readErr) {
		t.Fatalf("expected the read error, got %v", err)
	}
	if !body.closed {
		t.Fatal("body was not closed after a read error")
	}
}

// TestReadAndCloseBodyReturnsCloseError: a close failure on the successful read
// path is still surfaced.
func TestReadAndCloseBodyReturnsCloseError(t *testing.T) {
	closeErr := errors.New("close failed")
	body := &stubBody{closeErr: closeErr}
	if _, err := readAndCloseBody(body); !errors.Is(err, closeErr) {
		t.Fatalf("expected the close error, got %v", err)
	}
	if !body.closed {
		t.Fatal("body should be marked closed")
	}
}

// TestReadAndCloseBodyPrefersReadError: when both the read and the close fail,
// the read error is the primary cause and must win, while the body is still
// closed.
func TestReadAndCloseBodyPrefersReadError(t *testing.T) {
	readErr := errors.New("connection reset")
	closeErr := errors.New("close failed")
	body := &stubBody{readErr: readErr, closeErr: closeErr}
	_, err := readAndCloseBody(body)
	if !errors.Is(err, readErr) {
		t.Fatalf("expected the read error to win, got %v", err)
	}
	if errors.Is(err, closeErr) {
		t.Fatal("close error must not shadow the read error")
	}
	if !body.closed {
		t.Fatal("body was not closed when both operations failed")
	}
}

// TestReadAndCloseBodyDiscardsPartialDataOnReadError: io.ReadAll can return
// partial data together with an error; the helper must not hand half a body to
// the caller as if it were complete.
func TestReadAndCloseBodyDiscardsPartialDataOnReadError(t *testing.T) {
	readErr := errors.New("connection reset")
	body := &stubBody{data: []byte("partial"), readErr: readErr}
	data, err := readAndCloseBody(body)
	if !errors.Is(err, readErr) {
		t.Fatalf("expected the read error, got %v", err)
	}
	if data != nil {
		t.Fatalf("partial data must be discarded on a read error, got %q", data)
	}
	if !body.closed {
		t.Fatal("body was not closed after a partial read error")
	}
}

// TestReadAndCloseBodySuccess: the normal path returns the whole body, no
// error, and closes it.
func TestReadAndCloseBodySuccess(t *testing.T) {
	body := &stubBody{data: []byte("hello")}
	data, err := readAndCloseBody(body)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(data) != "hello" {
		t.Fatalf("expected body %q, got %q", "hello", data)
	}
	if !body.closed {
		t.Fatal("body was not closed on success")
	}
}
