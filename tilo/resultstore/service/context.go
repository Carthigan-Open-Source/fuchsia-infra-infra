// Copyright 2018 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package service

import (
	"context"

	"fuchsia.googlesource.com/infra/infra/fxctx"
)

const (
	// TestUUIDContextKey references a UUID to use for testing.
	TestUUIDContextKey = fxctx.ContextKey("test-uuid")
)

// GetTestUUID gets the test UUID, if present. Errors if the value is present or cannot be
// read from the Context.
func GetTestUUID(ctx context.Context) (string, error) {
	var uuid string

	if err := fxctx.Get(ctx, TestUUIDContextKey, &uuid); err != nil {
		return "", err
	}

	return uuid, nil
}

// SetTestUUID sets a UUID to use for testing.
func SetTestUUID(ctx context.Context, uuid string) (context.Context, error) {
	return fxctx.Set(ctx, TestUUIDContextKey, uuid)
}
