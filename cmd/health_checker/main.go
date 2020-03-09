// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	devicePkg "go.fuchsia.dev/infra/devices"
)

const usage = `usage: health_checker [options]

Checks the health of the attached device by checking to see if it can
discover and ping the device's netsvc address. A healthy device should be
running in Zedboot.
`

// Command line flag values
var (
	timeout           time.Duration
	configFile        string
	rebootIfUnhealthy bool
	forceReboot       bool
)

const (
	healthyState   = "healthy"
	unhealthyState = "unhealthy"
	logFile        = "/tmp/health_checker.log"
)

// DeviceHealthProperties contains health properties of a hardware device.
type HealthCheckResult struct {
	// Nodename is the hostname of the device that we want to boot on.
	Nodename string `json:"nodename"`

	// State is the health status of the device (either "healthy" or "unhealthy").
	State string `json:"state"`

	// ErrorMsg is the error message provided by the health check.
	ErrorMsg string `json:"error_msg"`
}

func printHealthCheckResults(checkResults []HealthCheckResult) error {
	output, err := json.Marshal(checkResults)
	if err != nil {
		return err
	}
	fmt.Println(string(output))
	return nil
}

func init() {
	flag.Usage = func() {
		fmt.Fprint(os.Stderr, usage)
		flag.PrintDefaults()
	}

	// First set the flags ...
	flag.StringVar(&configFile, "config", "/etc/catalyst/config.json",
		"The path of the json config file that contains the nodename of the device.")
	flag.DurationVar(&timeout, "timeout", 10*time.Second,
		"The timeout for checking each device. The format should be a value acceptable to time.ParseDuration.")
	flag.BoolVar(&rebootIfUnhealthy, "reboot", false, "If true, attempt to reboot the device if unhealthy.")
	flag.BoolVar(&forceReboot, "force-reboot", false, "If true, will skip health checks and reboot the device.")
}

func main() {
	flag.Parse()
	ctx := context.Background()
	configs, err := devicePkg.LoadDeviceConfigs(configFile)
	if err != nil {
		log.Fatal(err)
	}
	devices, err := devicePkg.CreateDevices(ctx, configs, nil)
	if err != nil {
		log.Fatal(err)
	}

	f, err := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	log.SetOutput(f)

	if forceReboot {
		for _, device := range devices {
			log.Printf("attempting forced device restart for: %s", device.Nodename())
			if err := device.Powercycle(ctx); err != nil {
				log.Printf("powercycle failed for device %s", device.Nodename())
			} else {
				log.Printf("forced restart for device %s is complete", device.Nodename())
			}
		}
		return
	}

	resultChannel := make(chan HealthCheckResult)
	for _, device := range devices {
		go func(device devicePkg.Device) {
			numFailedTransitions := 0
			for {
				if device.State() == devicePkg.Healthy {
					resultChannel <- HealthCheckResult{
						Nodename: device.Nodename(),
						State:    "healthy",
						ErrorMsg: "",
					}
					break
				}
				if device.State() == devicePkg.Unrecoverable {
					resultChannel <- HealthCheckResult{
						Nodename: device.Nodename(),
						// TODO(rudymathu): This should put the device in maintenance mode.
						State:    "unhealthy",
						ErrorMsg: "could not get device back into zedboot - unrecoverable",
					}
					break
				}
				if err := device.Transition(ctx); err != nil {
					log.Printf("transitioning %s resulted in this error: %v", device.Nodename(), err)
					numFailedTransitions += 1
					if numFailedTransitions > 3 {
						resultChannel <- HealthCheckResult{
							Nodename: device.Nodename(),
							State:    "unhealthy",
							ErrorMsg: "could not get device back into zedboot - too many failed attempts",
						}
						break
					}
				}
			}
		}(device)
	}

	var results []HealthCheckResult
	for i := 0; i < len(devices); i++ {
		result := <-resultChannel
		results = append(results, result)
	}
	if err := printHealthCheckResults(results); err != nil {
		log.Printf("failed to print health check result: %v", err)
	}
}
