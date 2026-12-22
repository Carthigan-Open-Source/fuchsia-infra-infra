#!/usr/bin/env python3
# Copyright 2023 The Fuchsia Authors. All rights reserved.
# Use of this source code is governed by a BSD-style license that can be
# found in the LICENSE file.
"""Test server that just listens on a socket.

This does the minimum amount of work to
1) open a unix domain socket file, bind it
2) start listening and consume any data

The important thing is that it creates a socket
after some delay.

This is only used by relay_test.go.
"""

import os
import socket
import sys
import time
from typing import Sequence


def extract_socket_path(arg: str) -> str:
    colon = arg.find(":")
    if colon != -1:
        arg = arg[colon + 1 :]
    comma = arg.find(",")
    if comma != -1:
        arg = arg[:comma]
    return arg


def sink(socket_arg: str) -> None:
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as s:
        s.bind(socket_arg)
        s.listen()
        conn, addr = s.accept()
        with conn:
            print(f"Connected by {addr}")
            while True:
                data = conn.recv(1024)
                if not data:
                    break
                # just sink the data, don't send it anywhere


def main(argv: Sequence[str]) -> None:
    socket_arg = extract_socket_path(argv[0])
    print("Snoozing...")
    time.sleep(1)  # intentional delay
    print(f"Sinking data on socket {socket_arg}")
    if os.path.exists(socket_arg):
        os.remove(socket_arg)

    # Run until interrupted
    try:
        sink(socket_arg)
    finally:
        print("Shutting down and cleaning up")
        os.remove(socket_arg)


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
