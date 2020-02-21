package devices

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.fuchsia.dev/infra/devices/power"
	"go.fuchsia.dev/tools/netboot"
)

// Vim represents a VIM2 (and eventually a VIM3)
type Vim struct {
	fuchsiaDevice
	fastbootSernum string
}

// NewVim initializes a Vim for use by other infra utilities.
func NewVim(config DeviceConfig) (*Vim, error) {
	// If the config doesn't have a fastboot serial number, this isn't a valid device.
	if config.FastbootSernum == "" {
		return nil, fmt.Errorf("device %s does not specify a fastboot serial number", config.Network.Nodename)
	}
	v := &Vim{
		fuchsiaDevice: fuchsiaDevice{
			power: power.NewWOLPowerManager(config.Network.Mac),
		},
		fastbootSernum: config.FastbootSernum,
	}
	if err := initFuchsiaDevice(&v.fuchsiaDevice, config); err != nil {
		return nil, err
	}

	// All transitions in Vim attempt to get the device into zedboot.
	transitionMap := map[DeviceState]*Transition{
		Initial: &Transition{
			PerformAction: v.serialRebootBootloader,
			Validate:      v.isInFastboot,
			SuccessState:  Healthy,
			FailureState:  "serial_failed",
		},
		"serial_failed": &Transition{
			PerformAction: v.PowercycleIntoBootloader,
			Validate:      v.isInFastboot,
			SuccessState:  Healthy,
			FailureState:  Unrecoverable,
		},
	}
	v.transitionMap = transitionMap
	return v, nil
}

// PowercycleIntoRecovery powercycles the device and then sends a serial command
// to boot into the recovery partition.
func (v *Vim) PowercycleIntoBootloader(ctx context.Context) error {
	if err := v.Powercycle(ctx); err != nil {
		return err
	}
	for i := 1; i < 5000; i++ {
		if err := v.SendSerialCommand(ctx, "f"); err != nil {
			return err
		}
		time.Sleep(1 * time.Millisecond)
	}
	return nil
}

// checkTransitionSuccess is the validation function used by all transitions
// performed by Vim. It checks that the device is in zedboot.
func (v *Vim) checkTransitionSuccess(ctx context.Context) error {
	// Give the device time to transition.
	time.Sleep(1 * time.Minute)
	client := netboot.NewClient(netbootTimeout)
	return deviceInZedboot(client, v.nodename)
}

// isInFastboot returns error if the device is not in fastboot.
func (v *Vim) isInFastboot(ctx context.Context) error {
	output, err := runSubprocess(ctx, []string{"fastboot", "devices"}, 0)
	if err != nil {
		return err
	}

	if !strings.Contains(string(output), v.fastbootSernum) {
		return fmt.Errorf("device %s is not in fastboot", v.nodename)
	}
	return nil
}

// ToTaskState puts the Vim into a state in which it can run a test task.
func (v *Vim) ToTaskState(ctx context.Context) error {
	images, err := DownloadImages(ctx)
	if err != nil {
		return err
	}
	fastbootCmd := buildFastbootCmd(ctx, v.fastbootSernum, images)
	_, err = runSubprocess(ctx, fastbootCmd, 10 * time.Second)
	return err
}
