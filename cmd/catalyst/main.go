// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can
// found in the LICENSE file.

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
)

const (
	failureExitCode = 1
	portEnvVar      = "NUC_SERVER_PORT"
	// chainloaderExitStr instructs a NUC to exit IPXE and boot from disk
	chainloaderExitStr = "#!ipxe\necho Catalyst chain loader\nexit 0\n"
)

var (
	imagesManifest   string
	deviceConfigPath string
	bootserverPath   string
)

func init() {
	flag.StringVar(&imagesManifest, "images", "", "Path to the images manifest json")
	flag.StringVar(&deviceConfigPath, "config", "", "Path to the device config file")
	flag.StringVar(&bootserverPath, "bootserver", "", "Path to the bootserver binary")
}

func rebootDevices(ctx context.Context, devices []*DeviceTarget) {
	errs := make(chan error)
	defer close(errs)
	for _, device := range devices {
		go func() {
			errs <- device.Restart(ctx)
		}()
	}
	for i := 0; i < len(devices); i++ {
		if err := <-errs; err != nil {
			log.Printf("%s\n", err)
		}
	}
}

// Runs a subprocess and sets up a handler that propagates SIGTERM on context cancel.
func runSubprocess(ctx context.Context, command []string) (int, error) {
	cmd := exec.Command(command[0], command[1:]...)

	// Spin off handler to exit subprocesses cleanly via SIGTERM.
	go func() {
		select {
		case <-ctx.Done():
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				log.Printf("exited cmd with error %v", err)
			}
		}
	}()

	// Ensure that the context still exists before running the subprocess.
	if ctx.Err() != nil {
		return failureExitCode, ctx.Err()
	}

	log.Printf("starting cmd: %v", command)
	err := cmd.Run()
	return cmd.ProcessState.ExitCode(), err
}

func initNUCServer(ctx context.Context, port int, devices []*DeviceTarget) (*http.Server, error) {
	mux := http.NewServeMux()
	chainloader := strings.NewReader(chainloaderExitStr)
	for _, device := range devices {
		endpoint := fmt.Sprintf("/%s.ipxe", device.Mac())
		mux.HandleFunc(endpoint, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s.ipxe", device.Mac()))
			io.Copy(w, chainloader)
		})
	}

	return &http.Server{
		Addr:    fmt.Sprintf(":%d", port),
		Handler: mux,
	}, nil
}

func execute(ctx context.Context, subcommandArgs []string) (int, error) {
	// Create DeviceTargets for each of the devices in the config file
	devices, err := createDeviceTargets(ctx, deviceConfigPath)
	if err != nil {
		return failureExitCode, err
	}

	// If the NUC_SERVER_PORT environment variable is set, start up
	// a webserver to serve nucs
	portStr := os.Getenv(portEnvVar)
	var srv *http.Server = nil

	// Clean up after tests
	defer func() {
		if srv != nil {
			if err := srv.Shutdown(ctx); err != nil {
				log.Printf("NUC server shutdown failed: %v", err)
			}
		}
		rebootDevices(ctx, devices)
	}()

	if portStr != "" {
		port, err := strconv.Atoi(portStr)
		if err != nil {
			return failureExitCode, err
		}
		srv, err = initNUCServer(ctx, port, devices)
		if err != nil {
			return failureExitCode, err
		}
		go srv.ListenAndServe()
	}

	// Execute bootserver for each node
	errs := make(chan error)
	exitCodes := make(chan int)
	for _, device := range devices {
		go func(device *DeviceTarget) {
			bootserverCmd := []string{
				bootserverPath,
				"-n", device.Nodename(),
				"--images", imagesManifest,
				"--pave-zedboot",
			}
			exitCode, err := runSubprocess(ctx, bootserverCmd)
			exitCodes <- exitCode
			errs <- err

		}(device)
	}

	// Wait for all of the bootservers to finish running and ensure success
	for i := 0; i < len(devices); i++ {
		if err, exitCode := <-errs, <-exitCodes; err != nil {
			log.Printf("bootserver exited with exit code: %d and error: %s\n", exitCode, err)
		}
	}
	if len(errs) > 0 {
		return failureExitCode, fmt.Errorf("bootserver subprocesses failed")
	}

	// Execute the passed in subcommand
	return runSubprocess(ctx, subcommandArgs)
}

func main() {
	// Initialize
	flag.Parse()

	// Handle SIGTERM
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	signals := make(chan os.Signal)
	defer func() {
		signal.Stop(signals)
		close(signals)
	}()
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)

	go func() {
		select {
		case <-signals:
			cancel()
		case <-ctx.Done():
		}
	}()

	exitCode, err := execute(ctx, flag.Args())
	if err != nil {
		log.Printf("%s\n", err)
	}
	os.Exit(exitCode)
}
