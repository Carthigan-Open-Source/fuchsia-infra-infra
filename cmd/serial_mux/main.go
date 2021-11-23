// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can
// found in the LICENSE file.

//go:build !darwin
// +build !darwin

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io/ioutil"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.fuchsia.dev/infra/serial"
	"golang.org/x/sync/errgroup"
)

const (
	retryInterval = 5 * time.Second
)

var (
	configPath string
	notify     bool
)

type Config struct {
	SerialPath       string `json:"serial"`
	SerialSocketPath string `json:"serial_socket"`
}

func init() {
	flag.StringVar(&configPath, "config", "/etc/device_management/device_config.json", "Path to the device config file")
	flag.BoolVar(&notify, "notify", false, "True if running as a systemd service, and we need to notify when ready")
}

// Notify systemd that we are ready.
func notifySd() error {
	if !notify {
		return nil
	}
	notifySocket := os.Getenv("NOTIFY_SOCKET")
	if notifySocket == "" {
		return errors.New("NOTIFY_SOCKET not set")
	}
	conn, err := net.Dial("unixgram", notifySocket)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("READY=1")); err != nil {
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

	eg, ctx := errgroup.WithContext(ctx)
	for _, c := range configs {
		log.Printf("starting mux at %s for serial line %s", c.SerialSocketPath, c.SerialPath)

		srv, err := serial.NewServer(c.SerialPath, c.SerialSocketPath, &serial.ServerOptions{})
		if err != nil {
			log.Printf("error initializing server: %s", err)
			continue
		}
		eg.Go(func() error {
			return srv.Run(ctx)
		})
	}
	if err := notifySd(); err != nil {
		return err
	}
	return eg.Wait()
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
