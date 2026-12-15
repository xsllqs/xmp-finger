package backend

import (
	"archive/zip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

//go:embed control_update.ps1
var controlPortableUpdateScript string

type controlUpdateFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}
type controlPortableManifest struct {
	Version string            `json:"version"`
	Files   map[string]string `json:"files"`
}
type controlInstallPlan struct {
	Root       string              `json:"root"`
	Stage      string              `json:"stage"`
	Backup     string              `json:"backup"`
	Executable string              `json:"executable"`
	Pending    string              `json:"pending"`
	Result     string              `json:"result"`
	Files      []controlUpdateFile `json:"files"`
}

func controlUpdateAllowed(name string) bool {
	if name == "Ant-Browser-Local.exe" || name == "runtime-lock.json" || name == "nowhere-lock.json" || name == "LICENSE" || name == "THIRD-PARTY-NOTICES.txt" || name == "使用说明.txt" {
		return true
	}
	return strings.HasPrefix(name, "bin/") || strings.HasPrefix(name, "chrome/bundled/") || strings.HasPrefix(name, "kernel-repair/")
}

func controlStagePortableUpdate(archivePath, stageRoot, version string) (string, []controlUpdateFile, error) {
	if !controlUpdateVersionPath(version) {
		return "", nil, fmt.Errorf("更新版本号无效")
	}
	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		return "", nil, err
	}
	defer archive.Close()
	if len(archive.File) > 5000 {
		return "", nil, fmt.Errorf("更新包文件数量过多")
	}
	const prefix = "Ant-Browser-Local/"
	var manifest controlPortableManifest
	for _, file := range archive.File {
		if file.Name == prefix+"managed-release.json" {
			stream, e := file.Open()
			if e != nil {
				return "", nil, e
			}
			e = json.NewDecoder(io.LimitReader(stream, 2<<20)).Decode(&manifest)
			stream.Close()
			if e != nil {
				return "", nil, e
			}
		}
	}
	if manifest.Version != version || len(manifest.Files) == 0 {
		return "", nil, fmt.Errorf("更新包版本清单不匹配")
	}
	if err = os.MkdirAll(stageRoot, 0700); err != nil {
		return "", nil, err
	}
	stage, err := os.MkdirTemp(stageRoot, "portable-stage-")
	if err != nil {
		return "", nil, err
	}
	success := false
	defer func() {
		if !success {
			baseAbs, baseErr := filepath.Abs(stageRoot)
			stageAbs, stageErr := filepath.Abs(stage)
			rel, relErr := filepath.Rel(baseAbs, stageAbs)
			if baseErr == nil && stageErr == nil && relErr == nil && filepath.Base(rel) == rel && strings.HasPrefix(rel, "portable-stage-") {
				_ = os.RemoveAll(stageAbs)
			}
		}
	}()
	var files []controlUpdateFile
	seen := map[string]bool{}
	var total uint64
	for _, file := range archive.File {
		if file.FileInfo().IsDir() {
			continue
		}
		if !strings.HasPrefix(file.Name, prefix) || file.Mode()&os.ModeSymlink != 0 {
			return "", nil, fmt.Errorf("更新包路径无效")
		}
		name := strings.TrimPrefix(file.Name, prefix)
		clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(name)))
		if name != clean || strings.ContainsAny(name, "\\:") || strings.HasPrefix(name, "/") || name == ".." || strings.HasPrefix(name, "../") || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
			return "", nil, fmt.Errorf("更新包包含不安全路径")
		}
		for _, part := range strings.Split(name, "/") {
			stem := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
			if part == "" || strings.TrimRight(part, ". ") != part || stem == "CON" || stem == "PRN" || stem == "AUX" || stem == "NUL" || (len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '1' && stem[3] <= '9') {
				return "", nil, fmt.Errorf("更新包含 Windows 不安全路径")
			}
		}
		key := strings.ToLower(name)
		if seen[key] {
			return "", nil, fmt.Errorf("更新包路径重复")
		}
		seen[key] = true
		if name == "managed-release.json" {
			continue
		}
		expected, ok := manifest.Files[name]
		if !ok || len(expected) != 64 {
			return "", nil, fmt.Errorf("更新文件缺少校验值：%s", name)
		}
		if !controlUpdateAllowed(name) && name != "config.yaml" {
			return "", nil, fmt.Errorf("更新包包含禁止覆盖的文件：%s", name)
		}
		if file.UncompressedSize64 > 2<<30 || total > (2<<30)-file.UncompressedSize64 {
			return "", nil, fmt.Errorf("更新包展开体积过大")
		}
		total += file.UncompressedSize64
		if total > 2<<30 {
			return "", nil, fmt.Errorf("更新包展开体积过大")
		}
		input, e := file.Open()
		if e != nil {
			return "", nil, e
		}
		var output *os.File
		var destination io.Writer = io.Discard
		if name != "config.yaml" {
			path := filepath.Join(stage, filepath.FromSlash(name))
			if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
				input.Close()
				return "", nil, e
			}
			output, e = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if e != nil {
				input.Close()
				return "", nil, e
			}
			destination = output
		}
		hash := sha256.New()
		_, e = io.Copy(io.MultiWriter(hash, destination), io.LimitReader(input, int64(file.UncompressedSize64)+1))
		input.Close()
		if output != nil {
			closeErr := output.Close()
			if e == nil {
				e = closeErr
			}
		}
		if e != nil {
			return "", nil, e
		}
		if hex.EncodeToString(hash.Sum(nil)) != expected {
			return "", nil, fmt.Errorf("更新文件校验失败：%s", name)
		}
		if name != "config.yaml" {
			files = append(files, controlUpdateFile{name, expected})
		}
	}
	for name := range manifest.Files {
		if !seen[strings.ToLower(name)] {
			return "", nil, fmt.Errorf("更新包缺少清单文件：%s", name)
		}
	}
	requiredFiles := []string{"Ant-Browser-Local.exe", "runtime-lock.json"}
	if seen[strings.ToLower(controlFuryPath+"/chrome.exe")] {
		requiredFiles = append(requiredFiles, controlFuryPath+"/chrome.exe", controlFuryPath+"/chrome.dll")
	} else {
		requiredFiles = append(requiredFiles, "chrome/bundled/chrome.exe", "chrome/bundled/chrome.dll")
	}
	for _, required := range requiredFiles {
		if !seen[strings.ToLower(required)] {
			return "", nil, fmt.Errorf("更新包缺少运行文件：%s", required)
		}
	}
	success = true
	return stage, files, nil
}
