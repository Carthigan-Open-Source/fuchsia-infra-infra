// Copyright 2018 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package botanist

import (
	"context"
	"encoding/json"
	"io"
)

// Device is an interface representing the core set of methods used in Botanist's driving
// of the testing workflow on a general device. Each device type will have an
// associated implementation, to which Botanist will delegate accordingly.
type Device interface {
	// Configure parses rawConfig per a schema particular to a given implementation. Must be
	// called before any other method.
	Configure(ctx context.Context, rawConfig json.RawMessage) error

	// StreamSystemLogs streams system output to the writer and does not block; context must
	// be used to cancel.
	StreamSystemLogs(ctx context.Context, writer io.Writer) error

	// Boot boots Fuchsia on the device and does not block until the booting is complete.
	Boot(ctx context.Context) error

	// GetTestOutput blocks until test output is available and then retrieves it.
	GetTestOutput(ctx context.Context) error
}
