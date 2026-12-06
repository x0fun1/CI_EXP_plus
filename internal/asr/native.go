package asr

import (
	"ci-trainer/internal/media"
	"encoding/binary"
	"encoding/json"
	"errors"
	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"
	"io"
	"os"
	"strconv"
	"strings"
)

const WorkerFlag = "--sensevoice-worker"

type Request struct {
	Files []string `json:"files"`
}

type Response struct {
	Texts []string `json:"texts,omitempty"`
	Error string   `json:"error,omitempty"`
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
		FeatConfig:     sherpa.FeatureConfig{SampleRate: 16000, FeatureDim: 80},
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
	for {
		var req Request
		if err := decoder.Decode(&req); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		resp := Response{}
		for _, file := range req.Files {
			text, err := transcript(recognizer, file)
			if err != nil {
				resp.Error = err.Error()
				break
			}
			resp.Texts = append(resp.Texts, text)
		}
		if err := encoder.Encode(resp); err != nil {
			return err
		}
	}
}

func transcript(recognizer *sherpa.OfflineRecognizer, file string) (string, error) {
	wav, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	pcm, err := media.WAVPCM(wav)
	if err != nil {
		return "", err
	}
	// Bound feature and attention memory on long recordings. The app's logical
	// segment timestamps stay intact even when inference uses smaller windows.
	const chunkBytes = 30 * 16000 * 2
	var parts []string
	for offset := 0; offset < len(pcm); offset += chunkBytes {
		chunk := pcm[offset:min(offset+chunkBytes, len(pcm))]
		// SenseVoice's LFR feature stack needs more than a few PCM frames.
		samples := make([]float32, max(3200, len(chunk)/2))
		for i := 0; i < len(chunk); i += 2 {
			samples[i/2] = float32(int16(binary.LittleEndian.Uint16(chunk[i:i+2]))) / 32768
		}
		stream := sherpa.NewOfflineStream(recognizer)
		stream.AcceptWaveform(16000, samples)
		recognizer.Decode(stream)
		result := stream.GetResult()
		sherpa.DeleteOfflineStream(stream)
		if text := strings.TrimSpace(result.Text); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, " "), nil
}
