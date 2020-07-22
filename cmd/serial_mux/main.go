package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io/ioutil"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"go.fuchsia.dev/fuchsia/tools/serial"
	"golang.org/x/sync/errgroup"
)

var (
	configPath string
)

type Config struct {
	// Path to the serial device.
	Serial string `json:"serial"`
	// Path to the serial socket.
	SerialSocket string `json:"serial_socket"`
}

func init() {
	flag.StringVar(&configPath, "config", "/etc/device_management/device_config.json", "path to the device config file")
}

func execute(ctx context.Context) error {
	configData, err := ioutil.ReadFile(configPath)
	if err != nil {
		return err
	}
	var configs []Config
	if err := json.Unmarshal(configData, &configs); err != nil {
		return err
	}

	var eg errgroup.Group
	for _, c := range configs {
		fmt.Printf("setting up mux for %s\n", c.Serial)
		serialDevice, err := serial.Open(c.Serial)
		if err != nil {
			return err
		}
		if err := os.Remove(c.SerialSocket); err != nil && !os.IsNotExist(err) {
			return err
		}
		addr := &net.UnixAddr{Name: c.SerialSocket, Net: "unix"}
		l, err := net.ListenUnix("unix", addr)
		if err != nil {
			return err
		}
		sOpts := serial.ServerOptions{
			StartAtEnd: true,
		}
		server := serial.NewServer(serialDevice, sOpts)
		eg.Go(func() error {
			if err := server.Run(ctx, l); err != nil && ctx.Err() == nil {
				return err
			}
			return nil
		})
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
		log.Fatalf("serial server error: %v", err)
	}
}
