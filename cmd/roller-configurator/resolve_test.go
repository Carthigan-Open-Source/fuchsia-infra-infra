// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.fuchsia.dev/infra/cmd/roller-configurator/proto"
	"google.golang.org/protobuf/encoding/prototext"
)

var testFiles = map[string]string{
	".gitmodules": `
		[submodule "path/to/submodule"]
			url = "https://example.com/lib"
		`,
}

func TestResolve(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "empty",
			input: `rollers: []`,
			want:  `[]`,
		},
		{
			name: "submodule roller",
			input: `rollers: [
				{
					submodule: {
						path: "path/to/submodule"
					}
				}
			]`,
			want: `[
				{
					"type": "submodule",
					"path": "path/to/submodule",
					"url": "https://example.com/lib"
				}
			]`,
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var config proto.Config
			if err := prototext.Unmarshal([]byte(tc.input), &config); err != nil {
				t.Fatal(err)
			}

			repoRoot := t.TempDir()
			writeFiles(t, repoRoot, testFiles)

			var output strings.Builder
			if err := resolve(context.Background(), repoRoot, &config, &output); err != nil {
				t.Fatal(err)
			}

			got := formatJSON(t, output.String())
			want := formatJSON(t, tc.want)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("Resolution diff (-want +got):\n%s", diff)
			}
		})
	}
}

func formatJSON(t *testing.T, jsonStr string) string {
	var m []map[string]any
	if err := json.Unmarshal([]byte(jsonStr), &m); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
