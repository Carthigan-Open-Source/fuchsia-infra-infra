// Copyright 2018 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package devices

import (
	"errors"
	"fmt"
	"io"
)

// TODO(IN-977) Clean this up per suggestions in go/fxr/251550

const (
	// Controller machines use 192.168.42.1/24 for swarming bots
	// This will broadcast to that entire subnet.
	botBroadcastAddr = "192.168.42.255:9"

	// Controller machines have multiple interfaces, currently
	// 'eno2' is used for swarming bots.
	botInterface = "eno2"
)

// PowerClient represents a power management configuration for a particular device.
type PowerClient struct {
	// Type is the type of manager to use.
	Type string `json:"type"`

	// Host is the network hostname of the manager, e.g. fuchsia-tests-pdu-001.
	Host string `json:"host"`

	// HostHwAddr is the ethernet MAC address of the manager,  e.g. 10:10:10:10:10:10
	HostMACAddr string `json:"host_mac_addr"`

	// Username is the username used to log in to the manager.
	Username string `json:"username"`

	// Password is the password used to log in to the manager..
	Password string `json:"password"`

	// PDUPort is the port the PDU uses to connect to this device.
	PDUPort int `json:"pdu_port"`
}

type Rebooter interface {
	reboot() error
}

type SerialRebooter struct {
	serial io.ReadWriter
}

// RebootDevice attempts to reboot the specified device into recovery, and
// additionally uses the given configuration to reboot the device if specified.
func (c PowerClient) RebootDevice(nodename string, serial io.ReadWriter) error {
	var rebooter Rebooter
	if serial != nil {
		rebooter = NewSerialRebooter(serial)
		return rebooter.reboot()
	}

	switch c.Type {
		case "amt":
			return AMTReboot(c.Host, c.Username, c.Password)
		case "wol":
			return WOLReboot(botBroadcastAddr, botInterface, c.HostMACAddr)
		case "pdu":
			return PDUReboot(c.PDUPort, c.Host, c.Username, c.Password)
		default:
			return errors.New(fmt.Sprintf("%v does not have serial, AMT, or WOL support. Cannot reboot.", nodename))
	}
}

func NewSerialRebooter(serial io.ReadWriter) *SerialRebooter {
	return &SerialRebooter{
		serial: serial,
	}
}

func (s *SerialRebooter) reboot() error {
	_, err := io.WriteString(s.serial, "\ndm reboot-recovery\n")
	return err
}

