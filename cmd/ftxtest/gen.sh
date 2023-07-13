#!/bin/bash

# module=PREFIX is needed to strip PREFIX off of go_package specified in .proto file
protoc --go_out=. --go_opt=module=go.fuchsia.dev/infra/cmd/ftxtest proto/{input,output}.proto
