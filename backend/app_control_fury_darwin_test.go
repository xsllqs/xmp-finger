//go:build darwin

package backend

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func TestXmpMacCarrierChild(t *testing.T) {
	if os.Getenv("XMP_FURY_CARRIER_CHILD") != "1" {
		return
	}
	for _, arg := range os.Args {
		if strings.HasPrefix(arg, "--fury-fp-fd=") {
			fd, _ := strconv.Atoi(strings.TrimPrefix(arg, "--fury-fp-fd="))
			file := os.NewFile(uintptr(fd), "inherited")
			data, err := io.ReadAll(file)
			if err != nil {
				os.Exit(2)
			}
			os.Stdout.Write(data)
			os.Exit(0)
		}
	}
	os.Exit(3)
}
func TestXmpMacInheritedFuryConfig(t *testing.T) {
	config := []byte(strings.Repeat(`{"profile":"private"}`, 10000))
	command := exec.Command(os.Args[0], "-test.run=^TestXmpMacCarrierChild$", "--")
	command.Env = append(os.Environ(), "XMP_FURY_CARRIER_CHILD=1")
	extra, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer extra.Close()
	command.ExtraFiles = []*os.File{extra}
	cleanup, err := controlAttachFuryConfig(command, config)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if command.Args[len(command.Args)-1] != "--fury-fp-fd=4" {
		t.Fatal(command.Args)
	}
	output, err := command.Output()
	if err != nil || !bytes.Equal(output, config) {
		t.Fatal("inherited configuration mismatch", err, len(output))
	}
}
