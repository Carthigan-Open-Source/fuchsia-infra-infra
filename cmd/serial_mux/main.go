// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can
// found in the LICENSE file.

// +build !darwin

package main

import (
	"context"
	"encoding/json"
	"flag"
	"io/ioutil"
	"log"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

const (
	retryInterval = 5 * time.Second
)

var (
	configPath string
)

type Config struct {
	SerialPath       string `json:"serial"`
	SerialSocketPath string `json:"serial_socket"`
}

func init() {
	flag.StringVar(&configPath, "config", "/etc/device_management/device_config.json", "Path to the device config file")
}

func runSingleMultiplexer(ctx context.Context, serialPath string, serialSocketPath string) error {
	serialDevice, err := Open(serialPath)
	if err != nil {
		return err
	}
	defer serialDevice.Close()
	if err := os.Remove(serialSocketPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	addr := &net.UnixAddr{Name: serialSocketPath, Net: "unix"}
	l, err := net.ListenUnix("unix", addr)
	if err != nil {
		return err
	}
	defer os.Remove(serialSocketPath)
	if err := os.Chmod(serialSocketPath, 0777); err != nil {
		return err
	}
	server := NewServer(int(serialDevice.Fd()), &ServerOptions{})
	if err := server.Run(ctx, l); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}

func execute(ctx context.Context) error {
	// Read and unmarshal the config.
	data, err := ioutil.ReadFile(configPath)
	if err != nil {
		return err
	}
	var configs []Config
	if err := json.Unmarshal(data, &configs); err != nil {
		return err
	}

	var wg sync.WaitGroup
	for _, c := range configs {
		wg.Add(1)
		go func(c Config) {
			log.Printf("starting mux at %s for serial line %s", c.SerialSocketPath, c.SerialPath)

			// Create a multiplexer. Keep retrying on failure. This will make this resistant to unexpected unplug
			// events.
			for range time.Tick(retryInterval) {
				if err := runSingleMultiplexer(ctx, c.SerialPath, c.SerialSocketPath); err != nil {
					log.Printf("serial server for %s failed with error: %v, retrying", c.SerialPath, err)
				} else {
					break
				}
			}
			wg.Done()
		}(c)
	}
	wg.Wait()
	return nil
}

func main() {
	flag.Parse()

	ctx, cancel := context.WithCancel(context.Background())

	// Have SIGTERM/SIGINT cancel the context.
	signals := make(chan os.Signal)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)

	go func() {
		select {
		case <-signals:
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := execute(ctx); err != nil {
		log.Fatal(err)
	}
}
