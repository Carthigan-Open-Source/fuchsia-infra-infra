// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/maruel/subcommands"
	"go.chromium.org/luci/auth"
	"go.chromium.org/luci/common/logging"
	"go.chromium.org/luci/common/logging/gologger"
	"go.chromium.org/luci/common/retry"
	"go.chromium.org/luci/common/retry/transient"

	"go.fuchsia.dev/infra/flagutil"
	"go.fuchsia.dev/infra/gerrit"
)

// TODO(danikay) Delete the old trigger-cq command once recipes have migrated to trigger-presubmit
func cmdTriggerCQ(authOpts auth.Options) *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "trigger-cq -host <gerrit-host> -project <gerrit-project> -change-num <change-num> [-wait] [-timeout <timeout>] [-dryrun]",
		ShortDesc: "Trigger CQ on a CL.",
		LongDesc:  "Trigger CQ on a CL.",
		CommandRun: func() subcommands.CommandRun {
			c := &triggerPresubmitRun{}
			c.Init(authOpts)
			return c
		},
	}
}

func cmdTriggerPresubmit(authOpts auth.Options) *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "trigger-presubmit -host <gerrit-host> -project <gerrit-project> -change-num <change-num> [-wait] [-timeout <timeout>] [-dryrun]",
		ShortDesc: "Trigger presubmit on a CL.",
		LongDesc:  "Trigger presubmit on a CL.",
		CommandRun: func() subcommands.CommandRun {
			c := &triggerPresubmitRun{}
			c.Init(authOpts)
			return c
		},
	}
}

type triggerPresubmitRun struct {
	commonFlags
	changeNum int64
	wait      bool
	timeout   time.Duration
	dryRun    bool
	labels    flagutil.RepeatedStringValue
}

func (c *triggerPresubmitRun) Init(defaultAuthOpts auth.Options) {
	c.commonFlags.Init(defaultAuthOpts)
	c.Flags.Int64Var(&c.changeNum, "change-num", 0, "Gerrit change number.")
	c.Flags.BoolVar(&c.wait, "wait", false, "If set, wait for presubmit to complete.")
	c.Flags.DurationVar(&c.timeout, "timeout", 0, "Wait this long for presubmit to finish; indefinite if not set.")
	// TODO(danikay) Delete dryrun flag once no longer in use.
	c.Flags.BoolVar(&c.dryRun, "dryrun", false, "If set, apply CQ+1; otherwise apply CQ+2.")
	c.Flags.Var(&c.labels, "labels", "If set, apply given labels. E.g. 'Commit-Queue=1'")
}

func (c *triggerPresubmitRun) Parse(a subcommands.Application, args []string) error {
	if err := c.commonFlags.Parse(); err != nil {
		return err
	}
	// TODO(danikay) Make labels flag required once we remove the dryrun flag
	if c.changeNum == 0 {
		return errors.New("-change-num is required")
	}
	return nil
}

func (c *triggerPresubmitRun) main(a subcommands.Application) error {
	ctx := context.Background()
	ctx = logging.SetLevel(ctx, c.logLevel)
	ctx = gologger.StdConfig.Use(ctx)
	authClient, err := newAuthClient(ctx, c.parsedAuthOpts)
	if err != nil {
		return err
	}
	client, err := gerrit.NewClient(c.gerritHost, c.gerritProject, authClient)
	if err != nil {
		return err
	}
	// Retry transient failures when setting presubmit label.
	setLabelRetryPolicy := transient.Only(func() retry.Iterator {
		return &retry.ExponentialBackoff{
			Limited: retry.Limited{
				Delay:   20 * time.Second,
				Retries: 3,
			},
			Multiplier: 1,
		}
	})

	labelMap := make(map[string]int32)
	for _, item := range c.labels {
		key, valueStr, ok := strings.Cut(item, "=")
		if !ok {
			return fmt.Errorf("invalid label format: %q", item)
		}

		value, err := strconv.ParseInt(valueStr, 10, 32)
		if err != nil {
			return err
		}
		labelMap[key] = int32(value)
	}

	if err := retry.Retry(ctx, setLabelRetryPolicy, func() error {
		return client.SetLabels(ctx, c.changeNum, true, labelMap)
	}, nil); err != nil {
		return err
	}
	if !c.wait {
		return nil
	}
	// Check for presubmit completion once a minute.
	retryPolicy := transient.Only(func() retry.Iterator {
		return &retry.ExponentialBackoff{
			Limited: retry.Limited{
				Delay:   time.Minute,
				Retries: -1,
			},
			Multiplier: 1,
		}
	})
	var cancel context.CancelFunc
	if c.timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}
	return retry.Retry(ctx, retryPolicy, func() error {
		return client.CheckPresubmitCompletion(ctx, c.changeNum, "")
	}, nil)
}

func (c *triggerPresubmitRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	if err := c.Parse(a, args); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}

	if err := c.main(a); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}
