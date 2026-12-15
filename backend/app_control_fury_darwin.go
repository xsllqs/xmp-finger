//go:build darwin

// SPDX-License-Identifier: AGPL-3.0-or-later
// File-descriptor carrier follows Fury v0.8.6 platform-rs/src/carrier.rs.
package backend

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
)

func controlAttachFuryConfig(command *exec.Cmd, config []byte) (func(), error) {
	if len(config) == 0 {
		return nil, fmt.Errorf("Fury 配置不能为空")
	}
	file, err := os.CreateTemp("", "xmp-fury-*.json")
	if err != nil {
		return nil, err
	}
	cleanup := func() { _ = file.Close() }
	// Unlink while empty. Only this descriptor and its inherited child can read it.
	if err = os.Remove(file.Name()); err != nil {
		cleanup()
		return nil, err
	}
	if _, err = file.Write(config); err != nil {
		cleanup()
		return nil, err
	}
	if _, err = file.Seek(0, 0); err != nil {
		cleanup()
		return nil, err
	}
	fd := 3 + len(command.ExtraFiles)
	command.ExtraFiles = append(command.ExtraFiles, file)
	command.Args = append(command.Args, "--fury-fp-fd="+strconv.Itoa(fd))
	return cleanup, nil
}
