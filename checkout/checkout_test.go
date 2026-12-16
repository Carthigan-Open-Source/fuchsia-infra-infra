// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package checkout

import (
	"errors"
	"strings"
	"testing"
)

func TestParseGitError(t *testing.T) {
	baseErr := errors.New("exit status 1")

	tests := []struct {
		name           string
		err            error
		stderr         string
		expectedErrStr string
	}{
		{
			name:           "no conflict, no fatal",
			err:            baseErr,
			stderr:         "some random output",
			expectedErrStr: baseErr.Error(),
		},
		{
			name:           "fatal error",
			err:            baseErr,
			stderr:         "fatal: some fatal error",
			expectedErrStr: "some fatal error. Original error: exit status 1",
		},
		{
			name:           "merge conflict",
			err:            baseErr,
			stderr:         "Auto-merging file.txt\nCONFLICT (content): Merge conflict in file.txt\nerror: could not apply ...",
			expectedErrStr: "merge conflict during rebase:\n\n```\nCONFLICT (content): Merge conflict in file.txt\n```\n\nOriginal error: exit status 1",
		},
		{
			name: "multiple conflicts",
			err:  baseErr,
			stderr: `Auto-merging file1.txt
CONFLICT (content): Merge conflict in file1.txt
Auto-merging file2.txt
CONFLICT (content): Merge conflict in file2.txt`,
			expectedErrStr: "merge conflict during rebase:\n\n```\nCONFLICT (content): Merge conflict in file1.txt\nCONFLICT (content): Merge conflict in file2.txt\n```\n\nOriginal error: exit status 1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := parseGitError(tt.err, tt.stderr)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tt.expectedErrStr) {
				t.Errorf("expected error string to contain %q, got %q", tt.expectedErrStr, err.Error())
			}
		})
	}
}
