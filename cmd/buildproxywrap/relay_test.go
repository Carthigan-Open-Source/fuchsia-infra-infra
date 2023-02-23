// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can
// found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestRunInterruptOnCancel(t *testing.T) {
	t.Run("kill cat", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(time.Millisecond*50))
		defer cancel()
		// 'cat' hangs indefinitely waiting for stdin.  Kill the cat.
		err := runInterruptOnCancel(ctx, "[cat] ", "cat")
		if err != nil {
			t.Errorf("test KillCat: expected no error.  Got %v", err)
		}
	})

	t.Run("normal exit", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(time.Second*5))
		defer cancel()
		// 'echo' will complete right away.
		err := runInterruptOnCancel(ctx, "[echo] ", "echo", "hello")
		if err != nil {
			t.Errorf("test NormalExit: expected no error.  Got %v", err)
		}
	})

	t.Run("nonzero exit", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(time.Second*5))
		defer cancel()
		// 'false' will fail right away with code 1.
		err := runInterruptOnCancel(ctx, "[false] ", "false")
		if err == nil {
			t.Errorf("test NonzeroExit: expected error.  Got nil")
		}
	})
}

func TestMultiRelayWrap(t *testing.T) {
	t.Run("wrapped command exit zero", func(t *testing.T) {
		fakeRelay := socketRelay{
			name:             "foo",
			socketFileName:   "foo.sock",
			socketPathEnvVar: "FOO_socket_path",
			serverAddr:       "foo-service.googleapis.com:443",
		}

		ctx := context.Background()
		// Fake temp dir name does not need to exist.
		// We don't really need a real 'socat' binary to test.
		err := multiRelayWrap(ctx, []*socketRelay{&fakeRelay}, "/tmp/foo.31415926", "echo", func(env []string) error {
			e := env[0]
			if !strings.HasPrefix(e, "FOO_socket_path=") {
				t.Errorf("TestMultiRelayWrap (zero): expected \"%q\" to start with \"%s\"", e, "FOO_socket_path=")
			}
			if !strings.HasSuffix(e, "foo.sock") {
				t.Errorf("TestMultiRelayWrap (zero): expected \"%q\" to end with \"%s\"", e, "foo.sock")
			}
			return nil
		})
		if err != nil {
			t.Errorf("TestMultiRelayWrap (zero): expected no error.  Got %v", err)
		}
	})

	t.Run("wrapped command exit nonzero", func(t *testing.T) {
		fakeRelay := socketRelay{
			name:             "bar",
			socketFileName:   "bar.sock",
			socketPathEnvVar: "BAR_socket_path",
			serverAddr:       "bar-service.googleapis.com:443",
		}

		ctx := context.Background()
		// 'cat' will run until interrupted
		err := multiRelayWrap(ctx, []*socketRelay{&fakeRelay}, "/tmp/foo.271828", "cat", func(env []string) error {
			e := env[0]
			if !strings.HasPrefix(e, "BAR_socket_path=") {
				t.Errorf("TestMultiRelayWrap (nonzero): expected \"%q\" to start with \"%s\"", e, "BAR_socket_path=")
			}
			if !strings.HasSuffix(e, "bar.sock") {
				t.Errorf("TestMultiRelayWrap (nonzero): expected \"%q\" to end with \"%s\"", e, "foo.sock")
			}
			// mimic nonzero exit
			return fmt.Errorf("exit 1")
		})
		if err == nil {
			t.Errorf("TestMultiRelayWrap (nonzero): expected error.  Got nil")
		}
	})
}
