// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.chromium.org/luci/common/clock"
	gerritpb "go.chromium.org/luci/common/proto/gerrit"
	"go.fuchsia.dev/infra/rpcutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type instantClock struct {
	now time.Time
}

func (c instantClock) Now() time.Time {
	return c.now
}

func (c instantClock) Sleep(ctx context.Context, _ time.Duration) clock.TimerResult {
	return clock.TimerResult{Time: c.now, Err: ctx.Err()}
}

func (c instantClock) NewTimer(ctx context.Context) clock.Timer {
	return &instantTimer{
		ctx: ctx,
		now: c.now,
		ch:  make(chan clock.TimerResult, 1),
	}
}

type instantTimer struct {
	ctx context.Context
	now time.Time
	ch  chan clock.TimerResult
}

func (t *instantTimer) GetC() <-chan clock.TimerResult {
	return t.ch
}

func (t *instantTimer) Reset(_ time.Duration) bool {
	wasActive := false
	select {
	case <-t.ch:
		wasActive = true
	default:
	}
	t.ch <- clock.TimerResult{Time: t.now, Err: t.ctx.Err()}
	return wasActive
}

func (t *instantTimer) Stop() bool {
	select {
	case <-t.ch:
		return true
	default:
		return false
	}
}

type fakeListChangesClient struct {
	handler func(req *gerritpb.ListChangesRequest) (*gerritpb.ListChangesResponse, error)
	reqs    []*gerritpb.ListChangesRequest
}

func (f *fakeListChangesClient) ListChanges(_ context.Context, req *gerritpb.ListChangesRequest, _ ...grpc.CallOption) (*gerritpb.ListChangesResponse, error) {
	f.reqs = append(f.reqs, req)
	return f.handler(req)
}

func TestSearchChangesWithClient(t *testing.T) {
	t.Parallel()

	t.Run("forwards query options directly", func(t *testing.T) {
		t.Parallel()
		client := &fakeListChangesClient{
			handler: func(_ *gerritpb.ListChangesRequest) (*gerritpb.ListChangesResponse, error) {
				return &gerritpb.ListChangesResponse{}, nil
			},
		}
		wantOpts := []gerritpb.QueryOption{
			gerritpb.QueryOption_ALL_REVISIONS,
			gerritpb.QueryOption_ALL_COMMITS,
			gerritpb.QueryOption_DETAILED_ACCOUNTS,
		}
		if _, err := searchChangesWithClient(t.Context(), client, "example-review.googlesource.com", "change:1001", wantOpts...); err != nil {
			t.Fatalf("searchChangesWithClient() unexpected error: %v", err)
		}
		if len(client.reqs) != 1 {
			t.Fatalf("got %d requests, want 1", len(client.reqs))
		}
		if diff := cmp.Diff(wantOpts, client.reqs[0].GetOptions()); diff != "" {
			t.Errorf("options diff (-want +got):\n%s", diff)
		}
	})

	t.Run("returns error when results are truncated at pagination limit", func(t *testing.T) {
		t.Parallel()
		t1 := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
		client := &fakeListChangesClient{
			handler: func(_ *gerritpb.ListChangesRequest) (*gerritpb.ListChangesResponse, error) {
				changes := make([]*gerritpb.ChangeInfo, 1001)
				for i := range changes {
					changes[i] = &gerritpb.ChangeInfo{
						Number:  int64(i + 1),
						Updated: timestamppb.New(t1.Add(-time.Duration(i) * time.Second)),
					}
				}
				return &gerritpb.ListChangesResponse{
					Changes:     changes,
					MoreChanges: true,
				}, nil
			},
		}
		got, err := searchChangesWithClient(t.Context(), client, "example-review.googlesource.com", "status:open")
		if err == nil {
			t.Fatalf("searchChangesWithClient() succeeded with %d changes, want truncation error", len(got))
		}
		if !strings.Contains(err.Error(), "exceeded pagination limit") {
			t.Errorf("error = %q, want substring %q", err.Error(), "exceeded pagination limit")
		}
		if got != nil {
			t.Errorf("got %d partial results on truncation error, want nil", len(got))
		}
	})

	t.Run("paginates across multiple pages", func(t *testing.T) {
		t.Parallel()
		t1 := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
		t2 := t1.Add(-time.Minute)
		client := &fakeListChangesClient{
			handler: func(req *gerritpb.ListChangesRequest) (*gerritpb.ListChangesResponse, error) {
				switch {
				case strings.Contains(req.GetQuery(), "after:"):
					return &gerritpb.ListChangesResponse{
						Changes: []*gerritpb.ChangeInfo{{Number: 2, Updated: timestamppb.New(t1)}},
					}, nil
				case strings.Contains(req.GetQuery(), "before:"):
					return &gerritpb.ListChangesResponse{
						Changes: []*gerritpb.ChangeInfo{{Number: 1, Updated: timestamppb.New(t2)}},
					}, nil
				default:
					return &gerritpb.ListChangesResponse{
						Changes:     []*gerritpb.ChangeInfo{{Number: 2, Updated: timestamppb.New(t1)}},
						MoreChanges: true,
					}, nil
				}
			},
		}
		got, err := searchChangesWithClient(t.Context(), client, "example-review.googlesource.com", "status:open")
		if err != nil {
			t.Fatalf("searchChangesWithClient() unexpected error: %v", err)
		}
		var nums []int64
		for _, cl := range got {
			nums = append(nums, cl.GetNumber())
		}
		if diff := cmp.Diff([]int64{2, 1}, nums); diff != "" {
			t.Errorf("change numbers diff (-want +got):\n%s", diff)
		}
	})

	t.Run("retries transient RPC error per page without re-fetching earlier pages", func(t *testing.T) {
		t.Parallel()
		t1 := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
		t2 := t1.Add(-time.Minute)
		var initialCalls, beforeCalls, afterCalls int
		client := &fakeListChangesClient{
			handler: func(req *gerritpb.ListChangesRequest) (*gerritpb.ListChangesResponse, error) {
				switch {
				case strings.Contains(req.GetQuery(), "after:"):
					afterCalls++
					return &gerritpb.ListChangesResponse{
						Changes: []*gerritpb.ChangeInfo{{Number: 2, Updated: timestamppb.New(t1)}},
					}, nil
				case strings.Contains(req.GetQuery(), "before:"):
					beforeCalls++
					if beforeCalls == 1 {
						return nil, status.Error(codes.Unavailable, "transient gerrit outage")
					}
					return &gerritpb.ListChangesResponse{
						Changes: []*gerritpb.ChangeInfo{{Number: 1, Updated: timestamppb.New(t2)}},
					}, nil
				default:
					initialCalls++
					return &gerritpb.ListChangesResponse{
						Changes:     []*gerritpb.ChangeInfo{{Number: 2, Updated: timestamppb.New(t1)}},
						MoreChanges: true,
					}, nil
				}
			},
		}
		ctx := clock.Set(t.Context(), instantClock{now: t1})
		got, err := searchChangesWithClient(ctx, client, "example-review.googlesource.com", "status:open")
		if err != nil {
			t.Fatalf("searchChangesWithClient() unexpected error: %v", err)
		}
		var nums []int64
		for _, cl := range got {
			nums = append(nums, cl.GetNumber())
		}
		if diff := cmp.Diff([]int64{2, 1}, nums); diff != "" {
			t.Errorf("change numbers diff (-want +got):\n%s", diff)
		}
		if initialCalls != 1 || beforeCalls != 2 || afterCalls != 1 {
			t.Errorf("call counts = (initial=%d, before=%d, after=%d), want (1, 2, 1)", initialCalls, beforeCalls, afterCalls)
		}
	})

	t.Run("does not retry non-retryable RPC error and discards partial results", func(t *testing.T) {
		t.Parallel()
		t1 := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
		var initialCalls, beforeCalls int
		client := &fakeListChangesClient{
			handler: func(req *gerritpb.ListChangesRequest) (*gerritpb.ListChangesResponse, error) {
				if strings.Contains(req.GetQuery(), "before:") {
					beforeCalls++
					return nil, status.Error(codes.InvalidArgument, "bad query")
				}
				initialCalls++
				return &gerritpb.ListChangesResponse{
					Changes:     []*gerritpb.ChangeInfo{{Number: 2, Updated: timestamppb.New(t1)}},
					MoreChanges: true,
				}, nil
			},
		}
		ctx := clock.Set(t.Context(), instantClock{now: t1})
		got, err := searchChangesWithClient(ctx, client, "example-review.googlesource.com", "status:open")
		if err == nil {
			t.Fatalf("searchChangesWithClient() succeeded with %v, want InvalidArgument error", got)
		}
		if st, ok := rpcutil.StatusFromError(err); !ok || st.Code() != codes.InvalidArgument {
			t.Errorf("error = %v, want gRPC InvalidArgument", err)
		}
		if got != nil {
			t.Errorf("got partial results %v on error, want nil", got)
		}
		if initialCalls != 1 || beforeCalls != 1 {
			t.Errorf("call counts = (initial=%d, before=%d), want (1, 1)", initialCalls, beforeCalls)
		}
	})
}
