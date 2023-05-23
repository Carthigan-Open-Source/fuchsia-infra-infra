#!/bin/bash

./gen.sh
rm -f /tmp/ftxtest.socket
nc -lU /tmp/ftxtest.socket >/dev/null &
LOGDOG_STREAM_SERVER_PATH=unix:/tmp/ftxtest.socket go run main.go <test/input.pb
