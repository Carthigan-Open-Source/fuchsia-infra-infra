// Copyright 2022 The Fuchsia Authors.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/ioutil"

	"github.com/maruel/subcommands"

	"go.fuchsia.dev/infra/cmd/size_check/sizes"
)

func cmdBudget() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "budget -binary-sizes-json-input <binary-sizes-json-input> -json-output <json-output>",
		ShortDesc: "Check if input binary sizes object exceeds one or more budgets.",
		LongDesc:  "Check if input binary sizes object exceeds one or more budgets.",
		CommandRun: func() subcommands.CommandRun {
			c := &budgetRun{}
			c.Init()
			return c
		},
	}
}

type budgetRun struct {
	subcommands.CommandRunBase
	binarySizesJSONInput string
	jsonOutput           string
}

func (c *budgetRun) Init() {
	c.Flags.StringVar(&c.binarySizesJSONInput, "binary-sizes-json-input", "", "Path for input binary sizes object as JSON.")
	c.Flags.StringVar(&c.jsonOutput, "json-output", "-", "Path to output budget check results.")
}

func (c *budgetRun) Parse() error {
	if c.binarySizesJSONInput == "" {
		return errors.New("-binary-sizes-json-input is required")
	}
	if c.jsonOutput == "" {
		return errors.New("-json-output is required")
	}
	return nil
}

func (c *budgetRun) main() error {
	jsonInput, err := ioutil.ReadFile(c.binarySizesJSONInput)
	if err != nil {
		return err
	}
	var rawBinarySizes map[string]interface{}
	if err := json.Unmarshal(jsonInput, &rawBinarySizes); err != nil {
		return err
	}
	sizes.Parse(rawBinarySizes)
	// TODO(atyfto): Implement budget checker.
	return nil
}

func (c *budgetRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	if err := c.Parse(); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	if err := c.main(); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}
