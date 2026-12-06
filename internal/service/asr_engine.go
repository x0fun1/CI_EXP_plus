package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	senseVoiceID = "sense-voice-small"
	youdaoID     = "youdao-r2t2"
)

// ASREngine owns one loaded recognizer for the lifetime of a review job.
type ASREngine interface {
	ModelID() string
	Load(modelDir string) error
	TranscribeWAV(wavPath string) (string, error)
	Close() error
}

func newASREngine(ctx context.Context, id string) (ASREngine, error) {
	switch id {
	case senseVoiceID:
		return &senseVoiceEngine{ctx: ctx}, nil
	case youdaoID:
		return &youdaoEngine{ctx: ctx}, nil
	default:
		return nil, fmt.Errorf("未知的语音识别模型 %q", id)
	}
}

type senseVoiceEngine struct {
	ctx  context.Context
	proc *nativeASR
}

func (e *senseVoiceEngine) ModelID() string { return senseVoiceID }

func (e *senseVoiceEngine) Load(dir string) error {
	if e.proc != nil {
		return errors.New("SenseVoice-Small 已加载")
	}
	model, err := locateModel(dir)
	if err != nil {
		return err
	}
	deadline, cancel := context.WithTimeout(e.ctx, 90*time.Second)
	defer cancel()
	e.proc, err = openNative(e.ctx, deadline, model)
	return err
}

func (e *senseVoiceEngine) TranscribeWAV(path string) (string, error) {
	if e.proc == nil {
		return "", errors.New("SenseVoice-Small 尚未加载")
	}
	deadline, cancel := context.WithTimeout(e.ctx, 5*time.Minute)
	defer cancel()
	texts, err := e.proc.recognize(deadline, path)
	if err != nil {
		return "", err
	}
	return texts[0], nil
}

func (e *senseVoiceEngine) Close() error {
	if e.proc != nil {
		e.proc.close()
		e.proc = nil
	}
	return nil
}

func locateModel(dir string) (asrModel, error) {
	config := asrModel{directory: dir, tokens: "tokens.txt"}
	if !filepath.IsAbs(dir) {
		return config, errors.New("模型目录必须是绝对路径")
	}
	for _, name := range []string{"model.int8.onnx", "model.onnx"} {
		if stat, err := os.Stat(filepath.Join(dir, name)); err == nil && stat.Mode().IsRegular() && stat.Size() > 0 {
			config.model = name
			break
		}
	}
	if config.model == "" {
		return config, errors.New("SenseVoice-Small 模型目录中缺少 ONNX 权重")
	}
	if stat, err := os.Stat(filepath.Join(dir, config.tokens)); err != nil || !stat.Mode().IsRegular() || stat.Size() == 0 {
		return config, errors.New("SenseVoice-Small 模型目录中缺少 tokens.txt")
	}
	return config, nil
}
