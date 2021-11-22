// Copyright 2021 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rpcutil

import (
	"context"
	"time"

	"go.chromium.org/luci/common/retry"
	"go.chromium.org/luci/common/retry/transient"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Exposed so that it can be overridden by unit tests to avoid sleeping during
// tests.
var retryDelay = 15 * time.Second

// Max number of times to try a request.
const maxAttempts = 4

// RequestWithRetries calls a function that makes an RPC request. If the
// function returns an RPC error (the error must not be wrapped) it will be
// retried as long as the error matches one of a known set of transient error
// codes, or one of the error codes listed in `extraTransientCodes`.
//
// TODO(olivernewman): Once we're on Go 1.18, use generics to have this function
// pass through the callback's return value, which will help simplify callsites:
//   RequestWithRetries[T any](Context, func() (T, error), ...codes.Code) (T, error)
func RequestWithRetries(ctx context.Context, f func() error, extraTransientCodes ...codes.Code) error {
	transientCodes := append(
		extraTransientCodes,
		codes.DataLoss,
		codes.DeadlineExceeded,
		codes.Internal,
		codes.Unavailable,
		codes.Unknown,
	)

	retryPolicy := transient.Only(func() retry.Iterator {
		return &retry.ExponentialBackoff{
			Limited: retry.Limited{
				Delay:   retryDelay,
				Retries: maxAttempts - 1,
			},
			Multiplier: 1.5,
		}
	})
	return retry.Retry(ctx, retryPolicy, func() error {
		if err := f(); err != nil {
			shouldRetry := false
			if s, ok := status.FromError(err); ok {
				for _, c := range transientCodes {
					if s.Code() == c {
						shouldRetry = true
						break
					}
				}
			}
			if shouldRetry {
				return transient.Tag.Apply(err)
			}
			return err
		}
		return nil
	}, nil)
}
