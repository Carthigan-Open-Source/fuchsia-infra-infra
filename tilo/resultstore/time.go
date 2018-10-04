// Copyright 2018 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package resultstore

import (
	"time"
)

// Clock tells the current time.  Time is always given in UTC.
type Clock interface {
	Now() time.Time
}

func NewClock() Clock {
	return clock{}
}

// NewFixedClock returns a clock that always tells the same time. This is useful for
// testing.
func NewFixedClock(moment time.Time) Clock {
	return fixedClock{moment: moment}
}

type clock struct{}

func (c clock) Now() time.Time {
	return time.Now().UTC()
}

type fixedClock struct {
	moment time.Time
}

func (c fixedClock) Now() time.Time {
	return c.moment.UTC()
}
