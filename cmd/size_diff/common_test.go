// Copyright 2024 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"testing"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
)

func Test_hasEnded(t *testing.T) {
	t.Parallel()

	tests := []struct {
		status buildbucketpb.Status
		want   bool
	}{
		{
			status: buildbucketpb.Status_SCHEDULED,
			want:   false,
		},
		{
			status: buildbucketpb.Status_STARTED,
			want:   false,
		},
		{
			status: buildbucketpb.Status_SUCCESS,
			want:   true,
		},
		{
			status: buildbucketpb.Status_FAILURE,
			want:   true,
		},
		{
			status: buildbucketpb.Status_CANCELED,
			want:   true,
		},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.status.String(), func(t *testing.T) {
			t.Parallel()
			if got := hasEnded(&buildbucketpb.Build{Status: tc.status}); got != tc.want {
				t.Errorf("hasEnded() = %v, want %v", got, tc.want)
			}
		})
	}
}
