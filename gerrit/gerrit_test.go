// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package gerrit

import (
	"context"
	"fmt"
	"maps"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/google/go-cmp/cmp"
	gerritpb "go.chromium.org/luci/common/proto/gerrit"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestGetChange(t *testing.T) {
	t.Parallel()
	tests := []struct {
		project   string
		changeNum int64
		expected  *gerritpb.ChangeInfo
	}{
		{
			project:   "test-project",
			changeNum: int64(123456),
			expected: &gerritpb.ChangeInfo{
				Number:          int64(123456),
				CurrentRevision: "bar",
				Revisions: map[string]*gerritpb.RevisionInfo{
					"foo": {Number: 1},
					"bar": {Number: 2},
				},
			},
		},
	}
	for _, test := range tests {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockGerritClient := gerritpb.NewMockGerritClient(ctrl)
		req := gerritpb.GetChangeRequest{
			Number:  test.changeNum,
			Options: []gerritpb.QueryOption{gerritpb.QueryOption_ALL_REVISIONS},
		}
		// Client returns a successful ChangeInfo response.
		resp := gerritpb.ChangeInfo{
			Number:          int64(123456),
			CurrentRevision: "bar",
			Revisions: map[string]*gerritpb.RevisionInfo{
				"foo": {Number: 1},
				"bar": {Number: 2},
			},
		}
		mockGerritClient.EXPECT().GetChange(gomock.Any(), &req).Return(&resp, nil)
		mockGerritClientWrapper := Client{
			client:  mockGerritClient,
			project: test.project,
		}
		ctx := context.Background()
		changeInfo, err := mockGerritClientWrapper.GetChange(ctx, test.changeNum, gerritpb.QueryOption_ALL_REVISIONS)
		if err != nil {
			t.Fatalf("got unexpected err: %s", err)
		}
		if diff := cmp.Diff(test.expected, changeInfo, cmp.Comparer(proto.Equal)); diff != "" {
			t.Fatalf("different (-want +got):\n%s", diff)
		}
	}
}

func TestGetRelatedChanges(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		project    string
		changeNum  int64
		revisionID string
		expected   *gerritpb.GetRelatedChangesResponse
	}{
		{
			name:       "success",
			project:    "test-project",
			changeNum:  int64(123456),
			revisionID: "2",
			expected: &gerritpb.GetRelatedChangesResponse{
				Changes: []*gerritpb.GetRelatedChangesResponse_ChangeAndCommit{
					{
						Number:   int64(123456),
						Patchset: 2,
						Commit:   &gerritpb.CommitInfo{Id: "commit-sha"},
						Status:   gerritpb.ChangeStatus_NEW,
					},
				},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			mockGerritClient := gerritpb.NewMockGerritClient(ctrl)
			req := gerritpb.GetRelatedChangesRequest{
				Number:     test.changeNum,
				Project:    test.project,
				RevisionId: test.revisionID,
			}
			mockGerritClient.EXPECT().GetRelatedChanges(gomock.Any(), &req).Return(test.expected, nil)
			mockGerritClientWrapper := Client{
				client:  mockGerritClient,
				project: test.project,
			}
			ctx := t.Context()
			resp, err := mockGerritClientWrapper.GetRelatedChanges(ctx, test.changeNum, test.revisionID)
			if err != nil {
				t.Fatalf("got unexpected err: %s", err)
			}
			if diff := cmp.Diff(test.expected, resp, cmp.Comparer(proto.Equal)); diff != "" {
				t.Fatalf("different (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCreateChange(t *testing.T) {
	t.Parallel()
	tests := []struct {
		project  string
		subject  string
		commit   string
		ref      string
		notify   gerritpb.Notify
		expected *gerritpb.ChangeInfo
	}{
		{
			project:  "test-project",
			subject:  "mock change",
			commit:   "foobar",
			ref:      "refs/heads/main",
			notify:   gerritpb.Notify_NOTIFY_NONE,
			expected: &gerritpb.ChangeInfo{Number: int64(123456)},
		},
	}
	for _, test := range tests {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockGerritClient := gerritpb.NewMockGerritClient(ctrl)
		req := gerritpb.CreateChangeRequest{
			Project:    test.project,
			Ref:        test.ref,
			Subject:    test.subject,
			BaseCommit: test.commit,
			Notify:     test.notify,
		}
		// Client returns a successful ChangeInfo response.
		resp := gerritpb.ChangeInfo{Number: int64(123456)}
		mockGerritClient.EXPECT().CreateChange(gomock.Any(), &req).Return(&resp, nil)
		mockGerritClientWrapper := Client{
			client:  mockGerritClient,
			project: test.project,
		}
		ctx := context.Background()
		changeInfo, err := mockGerritClientWrapper.CreateChange(ctx, test.subject, test.commit, test.ref)
		if err != nil {
			t.Fatalf("got unexpected err: %s", err)
		}
		if diff := cmp.Diff(test.expected, changeInfo, cmp.Comparer(proto.Equal)); diff != "" {
			t.Fatalf("different (-want +got):\n%s", diff)
		}
	}
}

func TestFailedCreateChange(t *testing.T) {
	t.Parallel()
	tests := []struct {
		project string
		subject string
		commit  string
		ref     string
		notify  gerritpb.Notify
	}{
		{
			project: "test-project",
			subject: "mock change",
			commit:  "foobar",
			ref:     "refs/heads/main",
			notify:  gerritpb.Notify_NOTIFY_NONE,
		},
	}
	for _, test := range tests {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockGerritClient := gerritpb.NewMockGerritClient(ctrl)
		req := gerritpb.CreateChangeRequest{
			Project:    test.project,
			Ref:        test.ref,
			Subject:    test.subject,
			BaseCommit: test.commit,
			Notify:     test.notify,
		}
		// Client returns an error upon CreateChange call.
		mockGerritClient.EXPECT().CreateChange(gomock.Any(), &req).Return(nil, fmt.Errorf("failed to create change"))
		mockGerritClientWrapper := Client{
			client:  mockGerritClient,
			project: test.project,
		}
		ctx := context.Background()
		changeInfo, err := mockGerritClientWrapper.CreateChange(ctx, test.subject, test.commit, test.ref)
		if err == nil {
			t.Fatalf("expected error, got nil")
		}
		if changeInfo != nil {
			t.Fatalf("expected nil change info, got %s", changeInfo)
		}
	}
}

func TestEditFile(t *testing.T) {
	t.Parallel()
	tests := []struct {
		project   string
		changeNum int64
		filepath  string
		contents  string
	}{
		{
			project:   "test-project",
			changeNum: int64(123456),
			filepath:  "path/to/file",
			contents:  "mock contents",
		},
	}
	for _, test := range tests {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockGerritClient := gerritpb.NewMockGerritClient(ctrl)
		req := gerritpb.ChangeEditFileContentRequest{
			Number:   test.changeNum,
			Project:  test.project,
			FilePath: test.filepath,
			Content:  []byte(test.contents),
		}
		// Client returns an empty, non-error response after editing file.
		mockGerritClient.EXPECT().ChangeEditFileContent(gomock.Any(), &req).Return(&emptypb.Empty{}, nil)
		mockGerritClientWrapper := Client{
			client:  mockGerritClient,
			project: test.project,
		}
		ctx := context.Background()
		err := mockGerritClientWrapper.EditFile(ctx, test.changeNum, test.filepath, test.contents)
		if err != nil {
			t.Fatalf("got unexpected err: %s", err)
		}
	}
}

func TestFailedEditFile(t *testing.T) {
	t.Parallel()
	tests := []struct {
		project   string
		changeNum int64
		filepath  string
		contents  string
	}{
		{
			project:   "test-project",
			changeNum: int64(123456),
			filepath:  "path/to/file",
			contents:  "mock contents",
		},
	}
	for _, test := range tests {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockGerritClient := gerritpb.NewMockGerritClient(ctrl)
		req := gerritpb.ChangeEditFileContentRequest{
			Number:   test.changeNum,
			Project:  test.project,
			FilePath: test.filepath,
			Content:  []byte(test.contents),
		}
		// Client returns an error.
		mockGerritClient.EXPECT().ChangeEditFileContent(gomock.Any(), &req).Return(nil, fmt.Errorf("failed to edit file"))
		mockGerritClientWrapper := Client{
			client:  mockGerritClient,
			project: test.project,
		}
		ctx := context.Background()
		err := mockGerritClientWrapper.EditFile(ctx, test.changeNum, test.filepath, test.contents)
		if err == nil {
			t.Fatalf("expected error, got nil")
		}
	}
}

func TestPublishEdits(t *testing.T) {
	t.Parallel()
	tests := []struct {
		project   string
		changeNum int64
	}{
		{
			project:   "test-project",
			changeNum: int64(123456),
		},
	}
	for _, test := range tests {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockGerritClient := gerritpb.NewMockGerritClient(ctrl)
		req := gerritpb.ChangeEditPublishRequest{
			Number:  test.changeNum,
			Project: test.project,
		}
		// Client returns an empty, non-error response after publishing eidts.
		mockGerritClient.EXPECT().ChangeEditPublish(gomock.Any(), &req).Return(&emptypb.Empty{}, nil)
		mockGerritClientWrapper := Client{
			client:  mockGerritClient,
			project: test.project,
		}
		ctx := context.Background()
		err := mockGerritClientWrapper.PublishEdits(ctx, test.changeNum)
		if err != nil {
			t.Fatalf("got unexpected err: %s", err)
		}
	}
}

func TestSetLabels(t *testing.T) {
	t.Parallel()
	tests := []struct {
		project   string
		changeNum int64
	}{
		{
			project:   "test-project",
			changeNum: int64(123456),
		},
	}
	for _, test := range tests {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockGerritClient := gerritpb.NewMockGerritClient(ctrl)
		changeReq := gerritpb.GetChangeRequest{
			Number:  test.changeNum,
			Options: []gerritpb.QueryOption{gerritpb.QueryOption_CURRENT_REVISION},
		}
		changeResp := gerritpb.ChangeInfo{CurrentRevision: "foobar"}
		mockGerritClient.EXPECT().GetChange(gomock.Any(), &changeReq).Return(&changeResp, nil)
		reviewReq := gerritpb.SetReviewRequest{
			Number:     test.changeNum,
			Project:    test.project,
			RevisionId: "foobar",
			Labels:     map[string]int32{commitQueueLabel: int32(1)},
		}
		reviewResp := gerritpb.ReviewResult{Labels: map[string]int32{commitQueueLabel: int32(1)}}
		// Client returns a ReviewResult which has CQ+1.
		mockGerritClient.EXPECT().SetReview(gomock.Any(), &reviewReq).Return(&reviewResp, nil)
		mockGerritClientWrapper := Client{
			client:  mockGerritClient,
			project: test.project,
		}
		ctx := context.Background()
		err := mockGerritClientWrapper.SetLabels(ctx, test.changeNum, true, map[string]int32{"Commit-Queue": 1})
		if err != nil {
			t.Fatalf("got unexpected err: %s", err)
		}
	}
}

func TestInvalidSetLabels(t *testing.T) {
	t.Parallel()
	tests := []struct {
		project   string
		changeNum int64
	}{
		{
			project:   "test-project",
			changeNum: int64(123456),
		},
	}
	for _, test := range tests {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockGerritClient := gerritpb.NewMockGerritClient(ctrl)
		changeReq := gerritpb.GetChangeRequest{
			Number:  test.changeNum,
			Options: []gerritpb.QueryOption{gerritpb.QueryOption_CURRENT_REVISION},
		}
		changeResp := gerritpb.ChangeInfo{CurrentRevision: "foobar"}
		mockGerritClient.EXPECT().GetChange(gomock.Any(), &changeReq).Return(&changeResp, nil)
		reviewReq := gerritpb.SetReviewRequest{
			Number:     test.changeNum,
			Project:    test.project,
			RevisionId: "foobar",
			Labels:     map[string]int32{commitQueueLabel: int32(1)},
		}
		reviewResp := gerritpb.ReviewResult{Labels: map[string]int32{commitQueueLabel: int32(0)}}
		// Client returns a ReviewResult which has the wrong label value.
		mockGerritClient.EXPECT().SetReview(gomock.Any(), &reviewReq).Return(&reviewResp, nil)
		mockGerritClientWrapper := Client{
			client:  mockGerritClient,
			project: test.project,
		}
		ctx := context.Background()
		mockGerritClientWrapper.SetLabels(ctx, test.changeNum, true, map[string]int32{"Commit-Queue": 1})
	}
}

func TestCheckCQCompletion(t *testing.T) {
	t.Parallel()
	tests := []struct {
		project     string
		changeNum   int64
		expectErr   bool
		gerritLabel string
		labels      map[string]*gerritpb.LabelInfo
	}{
		{
			project:   "test-project",
			changeNum: int64(123456),
		},
		{
			project:     "test-project",
			changeNum:   int64(123456),
			expectErr:   true,
			gerritLabel: "Verified",
		},
		{
			project:     "test-project",
			changeNum:   int64(123456),
			expectErr:   false,
			gerritLabel: "Verified",
			labels: map[string]*gerritpb.LabelInfo{
				"Verified": {
					Recommended: &gerritpb.AccountInfo{
						Name: "test",
					},
				},
			},
		},
		{
			project:     "test-project",
			changeNum:   int64(123456),
			expectErr:   false,
			gerritLabel: "Verified",
			labels: map[string]*gerritpb.LabelInfo{
				"Verified": {
					Approved: &gerritpb.AccountInfo{
						Name: "test",
					},
				},
			},
		},
		{
			project:     "test-project",
			changeNum:   int64(123456),
			expectErr:   false,
			gerritLabel: "Verified",
			labels: map[string]*gerritpb.LabelInfo{
				"Verified": {
					Rejected: &gerritpb.AccountInfo{
						Name: "test",
					},
				},
			},
		},
		{
			project:     "test-project",
			changeNum:   int64(123456),
			expectErr:   false,
			gerritLabel: "Verified",
			labels: map[string]*gerritpb.LabelInfo{
				"Verified": {
					Disliked: &gerritpb.AccountInfo{
						Name: "test",
					},
				},
			},
		},
	}
	for _, test := range tests {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockGerritClient := gerritpb.NewMockGerritClient(ctrl)
		req := gerritpb.GetChangeRequest{
			Number:  test.changeNum,
			Options: []gerritpb.QueryOption{gerritpb.QueryOption_LABELS},
		}
		resp := gerritpb.ChangeInfo{
			Labels: map[string]*gerritpb.LabelInfo{
				commitQueueLabel: {Value: int32(0)},
			},
		}
		maps.Copy(resp.Labels, test.labels)
		// Client returns an finished CQ response.
		mockGerritClient.EXPECT().GetChange(gomock.Any(), &req).Return(&resp, nil)
		mockGerritClientWrapper := Client{
			client:  mockGerritClient,
			project: test.project,
		}
		ctx := context.Background()
		err := mockGerritClientWrapper.CheckPresubmitCompletion(ctx, test.changeNum, test.gerritLabel)
		if test.expectErr {
			if err == nil {
				t.Fatalf("expected err, got nil")
			}
		} else if err != nil {
			t.Fatalf("got unexpected err: %s", err)
		}
	}
}

func TestCQDryRunPassed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		message     string
		expectErr   bool
		expected    bool
		gerritLabel string
		labels      map[string]*gerritpb.LabelInfo
	}{
		{
			message:   passedDryRunMessages[0],
			expectErr: false,
			expected:  true,
		},
		{
			message:   passedDryRunMessages[1],
			expectErr: false,
			expected:  true,
		},
		{
			message:   failedDryRunMessages[0],
			expectErr: false,
			expected:  false,
		},
		{
			message:   failedDryRunMessages[1],
			expectErr: false,
			expected:  false,
		},
		{
			message:   "some other message",
			expectErr: true,
			expected:  false,
		},
		{
			message:     "gerrit label recommended",
			expectErr:   false,
			expected:    true,
			gerritLabel: "Verified",
			labels: map[string]*gerritpb.LabelInfo{
				"Verified": {
					Recommended: &gerritpb.AccountInfo{
						Name: "test",
					},
				},
			},
		},
		{
			message:     "gerrit label approved",
			expectErr:   false,
			expected:    true,
			gerritLabel: "Verified",
			labels: map[string]*gerritpb.LabelInfo{
				"Verified": {
					Approved: &gerritpb.AccountInfo{
						Name: "test",
					},
				},
			},
		},
		{
			message:     "gerrit label rejected",
			expectErr:   false,
			expected:    false,
			gerritLabel: "Verified",
			labels: map[string]*gerritpb.LabelInfo{
				"Verified": {
					Rejected: &gerritpb.AccountInfo{
						Name: "test",
					},
				},
			},
		},
		{
			message:     "gerrit label nil",
			expectErr:   false,
			expected:    false,
			gerritLabel: "Verified",
			labels:      nil,
		},
	}
	changeNum := int64(123456)
	for _, test := range tests {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockGerritClient := gerritpb.NewMockGerritClient(ctrl)
		req := gerritpb.GetChangeRequest{
			Number:  changeNum,
			Options: []gerritpb.QueryOption{gerritpb.QueryOption_MESSAGES, gerritpb.QueryOption_LABELS},
		}
		resp := gerritpb.ChangeInfo{
			Messages: []*gerritpb.ChangeMessageInfo{
				{Message: "not the most recent message"},
				{Message: test.message},
			},
			Labels: test.labels,
		}
		mockGerritClient.EXPECT().GetChange(gomock.Any(), &req).Return(&resp, nil)
		mockGerritClientWrapper := Client{
			client:  mockGerritClient,
			project: "test-project",
		}
		ctx := context.Background()
		passed, err := mockGerritClientWrapper.PresubmitPassed(ctx, changeNum, test.gerritLabel)
		if test.expectErr {
			if err == nil {
				t.Fatalf("expected err, got nil")
			}
		} else if err != nil {
			t.Fatalf("got unexpected err: %v", err)
		}
		if passed != test.expected {
			t.Fatalf("expected %t, got %t", test.expected, passed)
		}
	}
}

func TestUnfinishedCheckCQCompletion(t *testing.T) {
	t.Parallel()
	tests := []struct {
		project   string
		changeNum int64
	}{
		{
			project:   "test-project",
			changeNum: int64(123456),
		},
	}
	for _, test := range tests {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockGerritClient := gerritpb.NewMockGerritClient(ctrl)
		req := gerritpb.GetChangeRequest{
			Number:  test.changeNum,
			Options: []gerritpb.QueryOption{gerritpb.QueryOption_LABELS},
		}
		resp := gerritpb.ChangeInfo{
			Labels: map[string]*gerritpb.LabelInfo{
				commitQueueLabel: {Value: int32(1)},
			},
		}
		// Client returns an unfinished CQ response.
		mockGerritClient.EXPECT().GetChange(gomock.Any(), &req).Return(&resp, nil)
		mockGerritClientWrapper := Client{
			client:  mockGerritClient,
			project: test.project,
		}
		ctx := context.Background()
		err := mockGerritClientWrapper.CheckPresubmitCompletion(ctx, test.changeNum, "")
		if err == nil {
			t.Fatalf("expected error, got nil")
		}
	}
}

func TestAbandonChange(t *testing.T) {
	t.Parallel()
	tests := []struct {
		project   string
		changeNum int64
		err       error
	}{
		{
			project:   "test-project",
			changeNum: int64(123456),
		},
		{
			project:   "test-project",
			changeNum: int64(123456),
			err:       status.New(codes.FailedPrecondition, "change is abandoned").Err(),
		},
	}
	for _, test := range tests {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockGerritClient := gerritpb.NewMockGerritClient(ctrl)
		req := gerritpb.AbandonChangeRequest{
			Number:  test.changeNum,
			Project: test.project,
		}
		resp := gerritpb.ChangeInfo{}
		mockGerritClient.EXPECT().AbandonChange(gomock.Any(), &req).Return(&resp, test.err)
		mockGerritClientWrapper := Client{
			client:  mockGerritClient,
			project: test.project,
		}
		ctx := context.Background()
		err := mockGerritClientWrapper.AbandonChange(ctx, test.changeNum)
		if err != nil {
			t.Fatalf("got unexpected err: %s", err)
		}
	}
}
