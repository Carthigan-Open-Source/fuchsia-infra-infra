package devices

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"cloud.google.com/go/storage"
)

var (
	envVarToPathMapping = map[string]string {
		"BOOTLOADER_PATH": "bootloader.img",
		"CATALYST_ZIRCONA_PATH": "zedboot.zbi",
		"CATALYST_VBMETAA_PATH": "zedboot.vbmeta",
	}
	fileToPartitionMapping = map[string]string {
		"bootloader.img": "tpl",
		"zedboot.zbi": "zircon_a",
		"zedboot.vbmeta": "vbmeta_a",
	}
)

// runSubprocess runs a command as a subprocess and properly handles signals and timeouts.
// It returns the stdout of the process.
func runSubprocess(ctx context.Context, cmdString []string, timeout time.Duration) ([]byte, error) {
	processCtx := ctx
	var cancel context.CancelFunc
	if timeout != 0 {
		processCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(processCtx, cmdString[0], cmdString[1:]...)

	// Spin up handler to exit subprocess cleanly on sigterm.
	processDone := make(chan bool, 1)
	go func() {
		select {
		case <-processDone:
		case <-ctx.Done():
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				log.Printf("exited cmd with error %v", err)
			}
		}
	}()

	// Ensure the context still exists before running the subprocess.
	if ctx.Err() != nil {
		return nil, nil
	}

	// Run command.
	cmd.Stderr = os.Stderr
	output, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	processDone <- true

	// Check exit code.
	if !cmd.ProcessState.Success() {
		return nil, fmt.Errorf("%s command returned nonzero exit code %d", cmdString[0], cmd.ProcessState.ExitCode())
	}

	return output, nil
}

// buildFastbootCmd takes in a serial number and list of image filenames to create
// the appropriate fastboot command.
func buildFastbootCmd(ctx context.Context, serialNumber string, filenames []string) []string {
	fastbootCmd := []string{"fastboot", "-s", serialNumber}

	for _, f := range filenames {
		partition := fileToPartitionMapping[f]
		fastbootCmd = append(fastbootCmd, []string{
			"erase", partition,
			"flash", partition, f,
		}...)
	}

	fastbootCmd = append(fastbootCmd, []string{
		"erase", "misc",
		"--set-active=a",
		"reboot",
	}...)
	log.Printf("constructed fastboot command: %v", fastbootCmd)

	return fastbootCmd
}

// DownloadImages is a helper that downloads all possible images from gcs.
// Returns a list of filenames downloaded on success.
func DownloadImages(ctx context.Context) ([]string, error) {
	var downloadedFilenames []string
	for envVarName, localPath := range envVarToPathMapping {
		remotePath := os.Getenv(envVarName)
		if remotePath != "" {
			if err := downloadImage(ctx, remotePath, localPath); err != nil {
				return nil, err
			}
			downloadedFilenames = append(downloadedFilenames, localPath)
		}
	}
	return downloadedFilenames, nil
}

// downloadImage is a helper that downloads the specified image from gcs
func downloadImage(ctx context.Context, gcsPath, localPath string) error {
	imageURL, err := url.Parse(gcsPath)
	if err != nil {
		return err
	}
	if imageURL.Scheme != "gs" {
		return fmt.Errorf("%s is not a valid gcs URL", gcsPath)
	}
	bucket := imageURL.Host
	client, err := storage.NewClient(ctx)
	if err != nil {
		return err
	}
	bkt := client.Bucket(bucket)

	// Get reader to GCS object.
	r, err := bkt.Object(strings.TrimLeft(imageURL.Path, "/")).NewReader(ctx)
	if err != nil {
		return err
	}
	defer r.Close()

	// Open a local zedboot file and download remote data into it.
	file, err := os.Create(localPath)
	if err != nil {
		return err
	}
	defer file.Close()

	if _, err := io.Copy(file, r); err != nil {
		return err
	}
	return nil
}