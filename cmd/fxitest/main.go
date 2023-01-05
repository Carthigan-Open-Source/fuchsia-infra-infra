package main

import (
	"context"
	"fmt"

	"github.com/golang/protobuf/ptypes/any"
	"go.chromium.org/luci/luciexe/build"
	fxiproto "go.fuchsia.dev/infra/cmd/fxitest/proto"
)

func main() {
	input := &fxiproto.InputProperties{}
	var writeOutputProps func(*any.Any)
	build.Main(input, &writeOutputProps, nil, func(ctx context.Context, extraArgs []string, state *build.State) error {
		fmt.Printf("Build started with args: %v\n", extraArgs)
		return nil // Mark the build as success
	})
}
