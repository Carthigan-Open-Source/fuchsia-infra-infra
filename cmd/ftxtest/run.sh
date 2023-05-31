#!/bin/bash

set -x

./gen.sh
LUCIEXE_FAKEBUILD=test/build.json go run -mod=vendor *.go -- -working-dir=$PWD
