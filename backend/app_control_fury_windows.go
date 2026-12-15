//go:build windows

package backend

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Like Fury's platform-rs/carrier, but with an explicit inherited-handle list.
// The payload has an owner-only ACL, cannot be reopened by name, and is deleted
// when its last inherited handle closes. The command line carries no JSON.
func controlAttachFuryConfig(command *exec.Cmd, config []byte) (func(), error) {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, err
	}
	descriptor, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return nil, err
	}
	path := filepath.Join(os.TempDir(), "ant-fury-"+generateUUID()+".json")
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	attrs := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: descriptor, InheritHandle: 1}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE|windows.DELETE, 0, &attrs, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_TEMPORARY|windows.FILE_FLAG_DELETE_ON_CLOSE, 0)
	if err != nil {
		return nil, fmt.Errorf("创建 Fury 配置句柄失败：%w", err)
	}
	file := os.NewFile(uintptr(handle), path)
	cleanup := func() { _ = file.Close() }
	if _, err = file.Write(config); err != nil {
		cleanup()
		return nil, err
	}
	if _, err = file.Seek(0, 0); err != nil {
		cleanup()
		return nil, err
	}
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	command.SysProcAttr.AdditionalInheritedHandles = append(command.SysProcAttr.AdditionalInheritedHandles, syscall.Handle(handle))
	command.Args = append(command.Args, "--fury-fp-file-handle="+strconv.FormatUint(uint64(handle), 10), "--do-not-de-elevate")
	return cleanup, nil
}
