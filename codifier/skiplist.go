// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package codifier

import (
	"errors"
	"fmt"
	"os"
)

// appendToFile adds the given contents to the given filepath.
func appendToFile(filePath, contents string) error {
	file, err := os.OpenFile(filePath, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("error opening file for append: %w", err)
	}
	defer file.Close()

	_, err = file.WriteString(contents)
	if err != nil {
		return fmt.Errorf("error writing to file for append: %w", err)
	}
	return nil
}

// skiplistAdd adds the given list of strings to the skiplist file, if not
// already present.
func skiplistAdd(skiplistfileName, comment string, items ...string) error {
	if len(items) == 0 {
		return errors.New("empty items list")
	}

	skiplist, err := orderedStringsFromFile(skiplistfileName)
	if err != nil {
		return err
	}

	var lines string
	for _, item := range items {
		if !skiplist.contains(item) {
			lines += item
			if comment != "" {
				lines += "   # " + comment
			}
			lines += "\n"
		}
	}
	if len(lines) == 0 {
		return nil
	}

	filePath, err := resolveGnPath("", skiplistfileName)
	if err != nil {
		return fmt.Errorf("can't resolve path for filename %q: %w", skiplistfileName, err)
	}

	if err := appendToFile(filePath, lines); err != nil {
		return fmt.Errorf("can't add to skiplist: %w", err)
	}
	return nil
}
