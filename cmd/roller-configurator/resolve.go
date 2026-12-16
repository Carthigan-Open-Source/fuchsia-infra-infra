// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"

	// "slices"

	"github.com/maruel/subcommands"
	"go.fuchsia.dev/infra/cmd/roller-configurator/proto"
)

func cmdResolve() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "resolve [-config <config-path>]",
		ShortDesc: "Resolve a rollers.textproto file.",
		LongDesc:  "Resolve a rollers.textproto file.",
		CommandRun: func() subcommands.CommandRun {
			c := &resolveRun{}
			c.Init()
			return c
		},
	}
}

type resolveRun struct {
	subcommands.CommandRunBase
	configPath string
}

func (c *resolveRun) Init() {
	c.Flags.StringVar(&c.configPath, "config", "rollers.textproto", "Path to the config file to validate.")
}

func (c *resolveRun) Parse() error {
	return nil
}

func (c *resolveRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	if err := c.Parse(); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	config, err := readConfig(c.configPath)
	if err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	// rollers.textproto files must be located in the repository root.
	repoRoot := filepath.Dir(c.configPath)
	if err := resolve(context.Background(), repoRoot, config, os.Stdout); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}

func resolve(ctx context.Context, repoRoot string, config *proto.Config, output io.Writer) error {
	out := []map[string]any{}
	for i, roller := range config.GetRollers() {
		toRollDesc := roller.ProtoReflect().Descriptor().Oneofs().ByName("to_roll")
		field := roller.ProtoReflect().WhichOneof(toRollDesc)
		if field == nil {
			return fmt.Errorf("entry %d is missing an entity to roll", i)
		}

		var toResolve interface {
			Resolve(ctx context.Context, params proto.ResolveParams) (map[string]any, error)
		}
		switch field.Name() { // TODO(olivernewman): Deduplicate this logic with validate.go.
		case "submodule":
			toResolve = roller.GetSubmodule()
		case "cipd_packages":
			toResolve = roller.GetCipdPackages()
		case "jiri_project":
			toResolve = roller.GetJiriProject()
		case "jiri_packages":
			toResolve = roller.GetJiriPackages()
		default:
			log.Panicf("unknown to_roll type: %q", field.Name())
		}

		resolved, err := proto.ProtoToMap(roller)
		if err != nil {
			return err
		}
		allNotifyEmails := roller.GetNotifyEmails()
		if !roller.GetOverrideDefaultNotifyEmails() {
			allNotifyEmails = append(allNotifyEmails, config.GetDefaultNotifyEmails()...)
		}
		if len(allNotifyEmails) > 0 {
			resolved["notify_emails"] = allNotifyEmails
		}
		delete(resolved, string(field.Name()))
		delete(resolved, "override_default_notify_emails")
		addl, err := toResolve.Resolve(ctx, proto.ResolveParams{
			RepoRoot:                    repoRoot,
			DefaultCheckoutJiriManifest: config.DefaultCheckoutJiriManifest,
		})
		if err != nil {
			return err
		}
		for k, v := range addl {
			resolved[k] = v
		}
		out = append(out, resolved)
	}
	enc := json.NewEncoder(output)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
