// +build darwin

package main

import (
	"errors"

	"go.fuchsia.dev/fuchsia/tools/net/netboot"
	devicePkg "go.fuchsia.dev/infra/devices"
)

// checkBroadcasting ensures that broadcast packets are being sent by the device
// is a no-op on NUCs
func checkBroadcasting(n *netboot.Client, device *devicePkg.DeviceTarget) error {
	return errors.New("broadcast check unimplemented on mac!")
}
