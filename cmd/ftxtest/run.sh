#!/bin/bash

set -x

./gen.sh
LUCIEXE_FAKEBUILD=test/build.json go run main.go -- -working-dir=$PWD
