// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

// Program to map Fuchsia devices to their associated serial connection on a
// controller machine.  Connects to all available serial connections on the
// controller machine, invokes `dlog` (kernel debug log) and attempts to
// extract nodename=(.*?) from netsvc start up.

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"io/ioutil"
	"log"
	"os/exec"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"go.fuchsia.dev/infra/serial"
)

const (
	// The default path under which /lib/udev/rules.d/60-serial.rules
	// will create serial device files with full identifiers.
	serialDir     = "/dev/serial/by-id"
	timeout       = 30 * time.Second
	rebootTimeout = 25 * time.Second
)

var (
	getFastbootSernums bool
)

type DeviceInfo struct {
	mac      string
	nodename string
	serial   string
}

func init() {
	flag.BoolVar(&getFastbootSernums, "get-fastboot-sernums", false, "Retrieve the fastboot serial numbers as well.")
}

func getDeviceInfo(fPath string) (*DeviceInfo, error) {
	device, err := serial.Open(fPath)
	defer device.Close()
	if err != nil {
		return nil, err
	}

	if _, err := io.WriteString(device, "\ndm reboot-recovery\n"); err != nil {
		return nil, err
	}
	time.Sleep(rebootTimeout)

	if _, err = io.WriteString(device, "\ndlog\n"); err != nil {
		return nil, err
	}

	nodenameRe := regexp.MustCompile("nodename='(.*?)'")
	macRe := regexp.MustCompile("macaddr: ([0-9a-f]{2}[:]){5}([0-9a-f]{2})")

	scanner := bufio.NewScanner(device)
	info := &DeviceInfo{
		nodename: "",
		mac:      "",
		serial:   "",
	}
	startTime := time.Now()
	for scanner.Scan() {
		if time.Since(startTime) >= timeout {
			break
		}
		line := scanner.Text()
		nodenameMatch := nodenameRe.FindStringSubmatch(line)
		macMatch := macRe.FindStringSubmatch(line)

		if nodenameMatch != nil {
			info.nodename = nodenameMatch[1]
		} else if macMatch != nil {
			info.mac = strings.Split(macMatch[0], " ")[1]
		}

		if info.nodename != "" && info.mac != "" {
			break
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	} else if info.nodename == "" && info.mac == "" {
		return nil, fmt.Errorf("info not found")
	}

	return info, nil
}

func runFastbootDevices(ctx context.Context) string {
	cmd := exec.CommandContext(ctx, "fastboot", "devices")
	output, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.Split(string(output), "\t")[0]
}

func runFastbootReboot(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "fastboot", "reboot")
	return cmd.Run()
}

func getSerialNumber(ctx context.Context, fPath string) (string, error) {
	device, err := serial.Open(fPath)
	defer device.Close()
	if err != nil {
		return "", err
	}
	if _, err := io.WriteString(device, "\ndm reboot-bootloader\n"); err != nil {
		return "", err
	}
	time.Sleep(rebootTimeout)
	if serial := runFastbootDevices(ctx); serial != "" {
		if err := runFastbootReboot(ctx); err != nil {
			return "", err
		}
		return serial, nil
	}
	return "", fmt.Errorf("could not get device into fastboot")
}

func prettyPrint(mapping map[string]*DeviceInfo) {
	fmt.Printf("nodename\tmac\tfastboot_sernum\tserial_path\n")
	for path, info := range mapping {
		fmt.Printf("%s\t%s\t%s\t%s\n", info.nodename, info.mac, info.serial, path)
	}
}

func execute(ctx context.Context) error {
	log.Printf("Starting serial mapping, this can take up to 15 minutes")
	// Get mac/nodename/ftdi mappings.
	mapping := make(map[string]*DeviceInfo)
	var mapLock sync.Mutex

	files, err := ioutil.ReadDir(serialDir)
	if err != nil {
		log.Fatalf("failed to readdir() %s: %s", serialDir, err)
	}

	log.Printf("Getting nodename/mac from device dlogs")
	var wg sync.WaitGroup
	wg.Add(len(files))
	for _, f := range files {
		fPath := path.Join(serialDir, f.Name())
		go func() {
			defer wg.Done()
			info, err := getDeviceInfo(fPath)
			if err != nil {
				log.Printf("could not get device info from %s: %v", fPath, err)
			} else {
				mapLock.Lock()
				mapping[fPath] = info
				mapLock.Unlock()
			}
		}()
	}
	wg.Wait()
	log.Printf("Done getting nodenames/macs")

	// If the user requested getting fastboot serial numbers, retrieve them.
	if getFastbootSernums {
		for k, v := range mapping {
			log.Printf("Getting fastboot serial number for %s", v.nodename)
			timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
			serial, err := getSerialNumber(timeoutCtx, k)
			cancel()
			if err != nil {
				log.Printf("failed to get fastboot serial number for %s: %v", v.nodename, err)
			} else {
				log.Printf("Done")
			}
			v.serial = serial
		}
	}

	// Print the results out.
	prettyPrint(mapping)
	return nil
}

func main() {
	ctx := context.Background()
	flag.Parse()

	if err := execute(ctx); err != nil {
		log.Fatal(err)
	}
}
