package devices

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.fuchsia.dev/infra/devices/power"
	"go.fuchsia.dev/tools/netboot"
)

var (
	
)

// ArmCDCether represents a generic arm cdcether  product. It currently encompasses
// 1) Sherlock
// 2) Astro
// 3) Nelson
type ArmCDCether struct {
	fuchsiaDevice
	fastbootSernum string
}

// NewArmCDCether initializes Astros, Sherlocks, and Nelsons as Arm CDCether  objects.
func NewArmCDCether(config DeviceConfig) (*ArmCDCether, error) {
	var powerManager powerManager = nil
	if config.Power != nil {
		port, err := strconv.Atoi(config.Power.PDUPort)
		if err != nil {
			return nil, err
		}
		powerManager = power.NewPDUPowerManager(
			config.Power.PDUIp,
			config.Power.Username,
			config.Power.Password,
			port,
		)
	}

	// If the config doesn't have a fastboot serial number, this isn't a valid device.
	if config.FastbootSernum == "" {
		return nil, fmt.Errorf("device %s does not specify a fastboot serial number", config.Network.Nodename)
	}

	sd := &ArmCDCether{
		fuchsiaDevice: fuchsiaDevice{
			power: powerManager,
		},
		fastbootSernum: config.FastbootSernum,
	}
	if err := initFuchsiaDevice(&sd.fuchsiaDevice, config); err != nil {
		return nil, err
	}

	// All transitions in a ArmCDCether attempt to get it into zedboot.
	transitionMap := map[DeviceState]*Transition{
		Initial: &Transition{
			PerformAction: sd.serialRebootBootloader,
			Validate:      sd.isInFastboot,
			SuccessState:  Healthy,
			FailureState:  "serial_failed",
		},
		"serial_failed": &Transition{
			PerformAction: sd.PowercycleIntoBootloader,
			Validate:      sd.isInFastboot,
			SuccessState:  Healthy,
			FailureState:  Unrecoverable,
		},
		Healthy: &Transition{
			PerformAction: sd.ToTaskState,
			Validate: sd.isInZedboot,
			SuccessState: Initial,
			FailureState: "flash_failed",
		}, 
	}
	sd.transitionMap = transitionMap
	return sd, nil
}

// PowercycleIntoRecovery powercycles the device and then sends a serial command
// to boot into the recovery partition.
func (s *ArmCDCether) PowercycleIntoBootloader(ctx context.Context) error {
	if err := s.Powercycle(ctx); err != nil {
		return err
	}
	for i := 1; i < 5000; i++ {
		if err := s.SendSerialCommand(ctx, "f"); err != nil {
			return err
		}
		time.Sleep(1 * time.Millisecond)
	}
	time.Sleep(1 * time.Second)
	if err := s.SendSerialCommand(ctx, "fastboot 0"); err != nil {
		return err
	}
	return nil
}

// checkBroadcasting 
func checkBroadcasting(n *netboot.Client) error {
	if _, err := n.Beacon(); err != nil {
		return err
	}
	return nil
}

// isInZedboot returns an error if the device is not in zedboot.
func (s *ArmCDCether) isInZedboot(ctx context.Context) error {
	client := netboot.NewClient(netbootTimeout)
	if err := checkBroadcasting(client); err != nil {
		return err
	}
	return deviceInZedboot(client, s.nodename)	
}

// isInFastboot returns error if the device is not in fastboot.
func (s *ArmCDCether) isInFastboot(ctx context.Context) error {
	output, err := runSubprocess(ctx, []string{"fastboot", "devices"}, 0)
	if err != nil {
		return err
	}

	if !strings.Contains(string(output), s.fastbootSernum) {
		return fmt.Errorf("device %s is not in fastboot", s.nodename)
	}
	return nil
}

// ToTaskState puts the ArmCDCether into a state in which it can run tasks.
func (s *ArmCDCether) ToTaskState(ctx context.Context) error {
	filenames, err := DownloadImages(ctx)
	if err != nil {
		return err
	}
	fastbootCmd := buildFastbootCmd(ctx, s.fastbootSernum, filenames)
	_, err = runSubprocess(ctx, fastbootCmd, 10 * time.Second)	
	return err
}
