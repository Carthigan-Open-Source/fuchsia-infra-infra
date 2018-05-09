// Copyright 2018 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package arduinorelay

import (
	"fmt"
	"io"
	"time"

	"fuchsia.googlesource.com/infra/infra/serial"
)

const baudRate = 115200

func Reboot(path string, port string) error {
	if len(port) != 1 {
		return fmt.Errorf("port must be exactly 1 byte in size")
	}

	// Open the device for writing with 10 second timeout.
	device, err := serial.Open(path, baudRate, 10)
	if err != nil {
		return err
	}

	// Turn off device.
	n, err := io.WriteString(device, port+"0")
	if err != nil {
		return err
	} else if n != 2 {
		return fmt.Errorf("failed to write all command bytes")
	}

	// Make sure the capacitors on the boards actually go
	// low before turning back on, otherwise we get "zombie" boards.
	time.Sleep(1 * time.Second)

	// Turn the device back on.
	n, err = io.WriteString(device, port+"1")
	if err != nil {
		return err
	} else if n != 2 {
		return fmt.Errorf("failed to write all command bytes")
	}
	return nil
}
