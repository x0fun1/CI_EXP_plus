package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
)

func verifyASRRequired(dir *os.Root, pkg asrPackage, allowLegacySenseVoice bool) error {
	if len(pkg.Required) == 0 {
		return errors.New("模型清单未列出必需的文件")
	}
	for _, filename := range pkg.Required {
		name, err := asrLocalPath(filename)
		if err != nil {
			return err
		}
		info, err := dir.Lstat(name)
		if errors.Is(err, os.ErrNotExist) && allowLegacySenseVoice && pkg.ID == "sense-voice-small" && filename == "model.int8.onnx" {
			info, err = dir.Lstat("model.onnx")
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("模型文件不完整: %s", filename)
		}
		if runtime.GOOS != "windows" && path.Base(filename) == "llama-server" && info.Mode().Perm()&0100 == 0 {
			return fmt.Errorf("运行程序没有执行权限: %s", filename)
		}
		if !matchesASRSize(pkg.Files, filename, info.Size()) && (len(pkg.MirrorFiles) == 0 || !matchesASRSize(pkg.MirrorFiles, filename, info.Size())) {
			return fmt.Errorf("模型文件大小不符: %s", filename)
		}
	}
	return nil
}

func matchesASRSize(artifacts []asrDownloadFile, name string, size int64) bool {
	for _, file := range artifacts {
		if file.Archive == "" && file.Size > 0 && path.Join(file.Prefix, file.Name) == name {
			return size == file.Size
		}
	}
	return true
}

func (m *ASRModelManager) senseVoiceLegacyDir() string {
	var configuration struct {
		Directory string `json:"senseVoiceDirectory"`
	}
	var candidates []string
	if data, err := os.ReadFile(filepath.Join(m.w.root, "settings.json")); err == nil {
		if json.Unmarshal(data, &configuration) == nil && filepath.IsAbs(configuration.Directory) {
			candidates = append(candidates, filepath.Clean(configuration.Directory))
		}
	}
	candidates = append(candidates, filepath.Join(m.w.root, "models", "sensevoice"))
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, "models", "sensevoice"), filepath.Join(dir, "..", "Resources", "models", "sensevoice"))
	}
	for _, candidate := range candidates {
		if senseVoiceLegacyWeight(candidate) != "" {
			return candidate
		}
	}
	return ""
}

func senseVoiceLegacyWeight(dir string) string {
	if tokens, err := os.Stat(filepath.Join(dir, "tokens.txt")); err != nil || !tokens.Mode().IsRegular() || tokens.Size() == 0 {
		return ""
	}
	for _, name := range []string{"model.int8.onnx", "model.onnx"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			return name
		}
	}
	return ""
}

func copyLegacySenseVoice(ctx context.Context, from string, to *os.Root) error {
	weight := senseVoiceLegacyWeight(from)
	if weight == "" {
		return errors.New("找不到旧版 SenseVoice 模型文件")
	}
	for _, name := range []string{weight, "tokens.txt"} {
		input, err := os.Open(filepath.Join(from, name))
		if err != nil {
			return err
		}
		info, err := input.Stat()
		if err == nil {
			if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxASRArtifactBytes {
				err = fmt.Errorf("旧版模型文件无效: %s", name)
			} else {
				err = copyASRFile(ctx, to, name, input, info.Size(), 0600)
			}
		}
		if err := errors.Join(err, input.Close()); err != nil {
			return err
		}
	}
	return nil
}
