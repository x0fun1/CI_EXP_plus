package asr

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"ci-trainer/internal/media"
	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"
)

const WorkerFlag = "--sensevoice-worker"

type Request struct {
	Path        string `json:"path"`
	StartSample int64  `json:"startSample"`
	Samples     int64  `json:"samples"`
}

type Response struct {
	Text  string `json:"text,omitempty"`
	Error string `json:"error,omitempty"`
}

// RunNative runs the CPU recognizer in a child process so an invalid native
// model or an ONNX runtime crash cannot terminate the recording application.
func RunNative(args []string, input io.Reader, output io.Writer) error {
	if len(args) != 3 {
		return errors.New("SenseVoice 工作进程参数无效")
	}
	threads, err := strconv.Atoi(args[2])
	if err != nil || threads < 1 || threads > 16 {
		return errors.New("SenseVoice 线程数无效")
	}
	config := sherpa.OfflineRecognizerConfig{
		FeatConfig:     sherpa.FeatureConfig{SampleRate: media.PCMRate, FeatureDim: 80},
		DecodingMethod: "greedy_search",
		ModelConfig: sherpa.OfflineModelConfig{
			SenseVoice: sherpa.OfflineSenseVoiceModelConfig{Model: args[0], Language: "auto", UseInverseTextNormalization: 1},
			Tokens:     args[1], NumThreads: threads, Provider: "cpu", ModelType: "sense_voice",
		},
	}
	encoder := json.NewEncoder(output)
	recognizer := sherpa.NewOfflineRecognizer(&config)
	if recognizer == nil {
		return encoder.Encode(Response{Error: "SenseVoice-Small 无法加载此模型"})
	}
	defer sherpa.DeleteOfflineRecognizer(recognizer)
	if err := encoder.Encode(Response{}); err != nil {
		return err
	}
	decoder := json.NewDecoder(input)
	var scratch transcriptScratch
	for {
		var req Request
		if err := decoder.Decode(&req); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		text, err := scratch.transcript(recognizer, req)
		resp := Response{Text: text}
		if err != nil {
			resp.Error = err.Error()
		}
		if err := encoder.Encode(resp); err != nil {
			return err
		}
	}
}

type transcriptScratch struct {
	pcm     []byte
	samples []float32
}

func (s *transcriptScratch) transcript(recognizer *sherpa.OfflineRecognizer, req Request) (string, error) {
	if !filepath.IsAbs(req.Path) || req.StartSample < 0 || req.Samples <= 0 {
		return "", errors.New("SenseVoice 原译音频范围无效")
	}
	file, layout, err := media.OpenWAV(req.Path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	if req.Samples > layout.Samples-req.StartSample {
		return "", errors.New("SenseVoice 原译音频范围超出 WAV 文件")
	}
	// Bound feature and attention memory on long recordings. The app's logical
	// segment stays intact even when inference uses smaller windows.
	const chunkSamples = 30 * media.PCMRate
	var parts []string
	for offset := int64(0); offset < req.Samples; offset += chunkSamples {
		length := int(min(chunkSamples, req.Samples-offset))
		s.pcm = resize(s.pcm, length*media.PCMFrameBytes)
		if _, err := file.ReadAt(s.pcm, layout.DataOffset+(req.StartSample+offset)*media.PCMFrameBytes); err != nil {
			return "", err
		}
		// SenseVoice's LFR feature stack needs more than a few PCM frames.
		s.samples = resize(s.samples, max(3200, length))
		for i := range length {
			s.samples[i] = float32(int16(binary.LittleEndian.Uint16(s.pcm[i*media.PCMFrameBytes:]))) / 32768
		}
		clear(s.samples[length:])
		stream := sherpa.NewOfflineStream(recognizer)
		if stream == nil {
			return "", errors.New("SenseVoice 无法创建识别流")
		}
		stream.AcceptWaveform(media.PCMRate, s.samples)
		recognizer.Decode(stream)
		result := stream.GetResult()
		sherpa.DeleteOfflineStream(stream)
		if result == nil {
			return "", errors.New("SenseVoice 未返回识别结果")
		}
		if text := strings.TrimSpace(result.Text); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, " "), nil
}

func resize[T any](buf []T, size int) []T {
	if cap(buf) < size {
		return make([]T, size)
	}
	return buf[:size]
}
