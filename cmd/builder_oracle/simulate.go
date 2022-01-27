// Copyright 2022 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"cloud.google.com/go/bigquery"
	"github.com/maruel/subcommands"
	"go.chromium.org/luci/auth"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
)

const simulateLongDesc = `Simulate the impact of adding or removing builders to/from CQ or CI.

Currently simulating changes to trigger-on-upload behavior is not supported.  Inputs should
be formatted as a comma separated string of builder names with no spaces.
`

func cmdSimulate(authOpts auth.Options) *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "simulate -cq-add builder_a -cq-add builder_b -ci-remove builder_c",
		ShortDesc: "Simulate builder configuration changes.",
		LongDesc:  simulateLongDesc,
		CommandRun: func() subcommands.CommandRun {
			c := &simulateCmd{}
			c.Init(authOpts)
			return c
		},
	}
}

type simulateCmd struct {
	commonFlags

	cqAdd    StringListValue
	cqRemove StringListValue
	ciAdd    StringListValue
	ciRemove StringListValue
}

type StringListValue struct {
	stringList []string
}

func (sl *StringListValue) String() string {
	var sb strings.Builder
	for _, str := range sl.stringList {
		sb.WriteString(str)
	}
	return sb.String()
}

func (sl *StringListValue) Set(s string) error {
	if sl.stringList != nil {
		sl.stringList = append(sl.stringList, s)
	} else {
		sl.stringList = []string{s}
	}
	return nil
}

func (sl *StringListValue) Get() []string {
	return sl.stringList
}

func (c *simulateCmd) Init(defaultAuthOpts auth.Options) {
	c.commonFlags.Init(defaultAuthOpts)
	c.Flags.Var(&c.cqAdd, "cq-add", "Builder to be added to presubmit, multiple instances of this flag are allowed")
	c.Flags.Var(&c.cqRemove, "cq-remove", "Builder to be removed from presubmit, multiple instances of this flag are allowed")
	c.Flags.Var(&c.ciAdd, "ci-add", "Builder to be added to CI, multiple instances of this flag are allowed")
	c.Flags.Var(&c.ciRemove, "ci-remove", "Builder to be removed from CI, multiple instances of this flag are allowed")
}

func (c *simulateCmd) parseArgs() error {
	if err := c.commonFlags.Parse(); err != nil {
		return err
	}
	return nil
}

func (c *simulateCmd) Run(a subcommands.Application, _ []string, _ subcommands.Env) int {
	if err := c.parseArgs(); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}

	if err := c.main(); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}

func (c *simulateCmd) main() error {
	ctx := context.Background()

	authenticator := auth.NewAuthenticator(ctx, auth.OptionalLogin, c.parsedAuthOpts)
	tokenSource, err := authenticator.TokenSource()
	if err != nil {
		if err == auth.ErrLoginRequired {
			fmt.Fprintf(os.Stderr, "You need to login first by running:\n")
			fmt.Fprintf(os.Stderr, "  luci-auth login -scopes %q\n", strings.Join(c.parsedAuthOpts.Scopes, " "))
		}
		return err
	}

	client, err := bigquery.NewClient(ctx, "fuchsia-infra", option.WithTokenSource(tokenSource))
	if err != nil {
		return err
	}

	output, err := runSimulation(ctx, client, c.cqAdd.Get(), c.cqRemove.Get(), c.ciAdd.Get(), c.ciRemove.Get())
	if err != nil {
		return err
	}

	return printOutput(output)
}

func runSimulation(ctx context.Context, client *bigquery.Client, cqAdd []string, cqRemove []string, ciAdd []string, ciRemove []string) (string, error) {
	return "", errors.New("simulate not implemented")
}

func runQuery(ctx context.Context, client *bigquery.Client, query string) ([]map[string]bigquery.Value, error) {
	q := client.Query(query)
	iter, err := q.Read(ctx)
	if err != nil {
		return nil, err
	}

	var rows []map[string]bigquery.Value
	for {
		row := make(map[string]bigquery.Value)
		err := iter.Next(&row)
		if err == iterator.Done {
			break
		} else if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}

	return rows, nil
}

func printOutput(output string) error {
	fmt.Print(output, "\n")
	return nil
}
