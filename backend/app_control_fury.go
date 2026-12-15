// SPDX-License-Identifier: AGPL-3.0-or-later
// Fury config templates and seed derivation adapted from Fury v0.8.6,
// Copyright 2026 Bogdan Shapovalov and the Fury authors.
package backend

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const controlFuryCoreID = "fury158"
const controlFuryVersion = "158.0.8127.89"
const controlFuryPath = "chrome/bundled/fury158"

//go:embed fury-intel.json
var controlFuryIntel []byte

//go:embed fury-nvidia.json
var controlFuryNvidia []byte

func controlFuryBinary(binary string) bool {
	return strings.EqualFold(filepath.Base(filepath.Dir(binary)), "fury158") || controlBundledFuryBinary(binary)
}
func (a *App) controlFuryAvailable() bool {
	info, err := os.Stat(a.controlBundledPath(controlFuryRelativeExecutable(runtime.GOOS)))
	return err == nil && !info.IsDir()
}
func controlFuryMix(z uint64) uint64 {
	z += 0x9e3779b97f4a7c15
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}
func controlFurySubSeed(seed uint64, purpose string) uint32 {
	h := seed
	for _, b := range []byte(purpose) {
		h = controlFuryMix(h ^ uint64(b))
	}
	return uint32(controlFuryMix(h) & 0x7fffffff)
}

func controlFuryFingerprintArgs(args []string) []string {
	seed, _ := strconv.ParseUint(controlArg(args, "--fingerprint"), 10, 64)
	cores := "16"
	platformVersion := "10.0.0"
	if seed%2 == 1 {
		cores = "24"
		platformVersion = "19.0.0"
	}
	args = controlSetArg(args, "--fingerprint-hardware-concurrency", cores)
	args = controlSetArg(args, "--fingerprint-platform-version", platformVersion)
	return controlSetArg(args, "--fingerprint-brand-version", controlFuryVersion)
}

func controlFuryConfig(profile *BrowserProfile) ([]byte, error) {
	seed, err := strconv.ParseUint(controlArg(profile.FingerprintArgs, "--fingerprint"), 10, 64)
	if err != nil || seed == 0 || seed > 2147483647 {
		return nil, fmt.Errorf("Fury 指纹种子无效，请重新生成指纹")
	}
	template := controlFuryIntel
	if seed%2 == 1 {
		template = controlFuryNvidia
	}
	var config map[string]any
	if err = json.Unmarshal(template, &config); err != nil {
		return nil, err
	}
	block := func(name string) map[string]any { return config[name].(map[string]any) }
	w, h := controlScreenSize(profile.FingerprintArgs)
	screen := block("screen")
	screen["width"] = w
	screen["height"] = h
	screen["availWidth"] = w
	screen["availHeight"] = h - 40
	screen["availTop"] = 0
	screen["availLeft"] = 0
	screen["devicePixelRatio"] = 1
	language := controlArg(profile.FingerprintArgs, "--lang")
	if language == "" {
		language = "en-US"
	}
	accept := controlArg(profile.FingerprintArgs, "--accept-lang")
	if accept == "" {
		accept = language
	}
	languages := []string{}
	for _, value := range strings.Split(accept, ",") {
		value = strings.TrimSpace(strings.SplitN(value, ";", 2)[0])
		if value != "" {
			languages = append(languages, value)
		}
	}
	block("navigator")["languages"] = languages
	zone := controlArg(profile.FingerprintArgs, "--timezone")
	if zone == "" || zone == "system" {
		zone = "America/Los_Angeles"
	}
	block("locale")["timezone"] = zone
	block("locale")["locale"] = language
	noise := block("noise")
	noise["canvasSeed"] = controlFurySubSeed(seed, "canvas")
	noise["audioSeed"] = controlFurySubSeed(seed, "audio")
	noise["deviceIdSalt"] = controlFurySubSeed(seed, "deviceId")
	block("window")["profileName"] = profile.ProfileName
	// Keep genuine, paired CPU/memory/GPU capability tables from each persona.
	// Profile-specific display and language settings remain independent choices.
	return json.Marshal(config)
}

func controlFuryLaunchArgs(args []string) []string {
	out := []string{}
	for _, arg := range args {
		key := strings.ToLower(strings.SplitN(arg, "=", 2)[0])
		if strings.HasPrefix(key, "--fingerprint") || strings.HasPrefix(key, "--fury-") || key == "--disable-spoofing" || key == "--timezone" {
			continue
		}
		out = append(out, arg)
	}
	return append(out, "--disable-field-trial-config")
}

func controlPrepareFuryCommand(command *exec.Cmd, profile *BrowserProfile) (func(), error) {
	if controlOfficialBinary(command.Path) {
		command.Args = append([]string{command.Args[0]}, controlOfficialArgs(command.Args[1:])...)
		return func() {}, nil
	}
	if !controlFuryBinary(command.Path) {
		return func() {}, nil
	}
	config, err := controlFuryConfig(profile)
	if err != nil {
		return nil, err
	}
	command.Args = append([]string{command.Args[0]}, controlFuryLaunchArgs(command.Args[1:])...)
	return controlAttachFuryConfig(command, config)
}
