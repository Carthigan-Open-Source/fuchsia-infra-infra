#!/bin/bash

./gen.sh
rm -f /tmp/fxitest.socket
nc -lU /tmp/fxitest.socket >/dev/null &
LOGDOG_STREAM_SERVER_PATH=unix:/tmp/fxitest.socket go run main.go <test/input.pb
