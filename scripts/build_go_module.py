# Copyright 2026 The Fuchsia Authors. All rights reserved.
# Use of this source code is governed by a BSD-style license that can be
# found in the LICENSE file.

import subprocess
import os
import argparse
import sys

def build_go_module(module_name: str, recipes_dir: str, cmd_dir: str):
    """
    Builds a Go module with the specified parameters.

    Args:
        module_name (str): The name of the module to build.
        recipes_dir (str): The path to the recipes repository.
        cmd_dir (str): The path to the cmd directory.
    """
    if not os.path.isdir(recipes_dir):
        print(f"Error: RECIPES_DIR '{recipes_dir}' is not a valid directory.", file=sys.stderr)
        return
    if not os.path.isdir(cmd_dir):
        print(f"Error: CMD_DIR'{cmd_dir}' is not a valid directory.", file=sys.stderr)
        return

    output_path = os.path.join(recipes_dir, "recipe_modules", module_name, "resources", module_name)
    source_path = os.path.join(cmd_dir, module_name)

    # Ensure the output directory exists
    output_dir = os.path.dirname(output_path)
    os.makedirs(output_dir, exist_ok=True)

    command = [
        "go", "build",
        "-o", output_path,
        "-buildvcs=false",
        "-trimpath",
        "-ldflags=-s -w -buildid=",
        source_path
    ]

    env = os.environ.copy()
    env["CGO_ENABLED"] = "0"

    print(f"Running command: {' '.join(command)}")
    print(f"With environment: CGO_ENABLED={env['CGO_ENABLED']}")

    try:
        result = subprocess.run(
            command,
            env=env,
            check=True,  # Raise an exception for non-zero exit codes
            capture_output=True,
            text=True
        )
        print("Build successful!")
        if result.stdout:
            print("Stdout:\n", result.stdout)
        if result.stderr:
            print("Stderr:\n", result.stderr)
    except subprocess.CalledProcessError as e:
        print(f"Error during build:", file=sys.stderr)
        print(f"Command failed with exit code {e.returncode}", file=sys.stderr)
        if e.stdout:
            print("Stdout:\n", e.stdout, file=sys.stderr)
        if e.stderr:
            print("Stderr:\n", e.stderr, file=sys.stderr)
    except FileNotFoundError:
        print("Error: 'go' command not found. Make sure Go is installed and in your PATH.", file=sys.stderr)

if __name__ == "__main__":
    parser = argparse.ArgumentParser(description="Build a Go module for recipes.")
    parser.add_argument("module_name", help="The name of the module to build (e.g., mymodule)")
    parser.add_argument("recipes_dir", help="The path to the recipes repository")
    parser.add_argument("cmd_dir", help="The path to the cmd directory (e.g., ./cmd)")

    args = parser.parse_args()

    build_go_module(args.module_name, args.recipes_dir, args.cmd_dir)