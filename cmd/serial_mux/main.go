package main

import (
	"context"
	"flag"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"go.fuchsia.dev/fuchsia/tools/serial"
)

var (
	serialPath string
	serialSocketPath string
)

func init() {
	flag.StringVar(&serialPath, "serial", "", "Path to the serial device")
	flag.StringVar(&serialSocketPath, "socket", "", "Path to the socket you wish to create")
}

func execute(ctx context.Context) error {
	serialDevice, err := serial.Open(serialPath)
	if err != nil {
		return err
	}
	if err := os.Remove(serialSocketPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	addr := &net.UnixAddr{Name: serialSocketPath, Net: "unix"}
	l, err := net.ListenUnix("unix", addr)
	if err != nil {
		return err
	}
	sOpts := serial.ServerOptions{
		StartAtEnd: true,
	}
	server := serial.NewServer(serialDevice, sOpts)
	if err := server.Run(ctx, l); err != nil && ctx.Err() == nil {
		return err
	}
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
		log.Fatalf("serial server error: %v", err)
	}
}
