// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

//go:build linux

package rbetree

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func sysSetxattr(path, attr string, data []byte) error {
	return unix.Setxattr(path, attr, data, 0)
}

func sysGetxattr(path, attr string) ([]byte, error) {
	var buf [256]byte
	n, err := unix.Getxattr(path, attr, buf[:])
	if err == nil {
		return append([]byte(nil), buf[:n]...), nil
	}
	if !errors.Is(err, syscall.ERANGE) {
		return nil, err
	}
	sz, err := unix.Getxattr(path, attr, nil)
	if err != nil {
		return nil, err
	}
	if sz <= 0 {
		return nil, nil
	}
	large := make([]byte, sz)
	n, err = unix.Getxattr(path, attr, large)
	if err != nil {
		return nil, err
	}
	return large[:n], nil
}

// sysMknodReg creates an empty regular file with mode perm (subject to umask). Unlike
// open(O_CREAT), it leaves no file descriptor to close, which on casfs also skips the
// cas_open path.
func sysMknodReg(path string, perm uint32) error {
	return unix.Mknod(path, unix.S_IFREG|perm, 0)
}

// currentUmask returns the process umask from /proc/self/status (Linux >= 4.7), without
// the set-and-restore race of umask(2). Falls back to assuming bits may be stripped.
func currentUmask() uint32 {
	b, err := os.ReadFile("/proc/self/status")
	if err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(line, "Umask:"); ok {
				if m, err := strconv.ParseUint(strings.TrimSpace(v), 8, 32); err == nil {
					return uint32(m)
				}
			}
		}
	}
	return 0o777
}

func sysLutimesNano(path string, mtime time.Time) error {
	ts := unix.NsecToTimespec(mtime.UnixNano())
	times := []unix.Timespec{ts, ts}
	return unix.UtimesNanoAt(unix.AT_FDCWD, path, times, unix.AT_SYMLINK_NOFOLLOW)
}

type inodeKey struct {
	dev, ino uint64
}

// hardlinkKey returns the (dev, ino) key for fi when it has more than one hard link
// (Nlink > 1), so BuildTree can reuse its digest without hashing the same inode twice.
func hardlinkKey(fi os.FileInfo) (inodeKey, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Nlink <= 1 {
		return inodeKey{}, false
	}
	return inodeKey{dev: uint64(st.Dev), ino: uint64(st.Ino)}, true
}
