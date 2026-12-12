package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
)

const (
	PCMRate       = 16000
	CaptureRate   = 48000
	PCMFrameBytes = 2
	MaxWAVPCMSize = (1 << 32) - 37 // Standard RIFF/WAV stores its size in a uint32.
)

type WAVLayout struct {
	DataOffset int64
	Samples    int64
	Rate       int
}

// OpenWAV inspects only the RIFF headers of a 16 kHz mono 16-bit PCM file.
func OpenWAV(path string) (*os.File, WAVLayout, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, WAVLayout{}, err
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("本地音频不是普通文件")
	}
	if err != nil {
		file.Close()
		return nil, WAVLayout{}, err
	}
	layout, err := readWAVLayout(file, info.Size(), false)
	if err != nil {
		file.Close()
		return nil, WAVLayout{}, err
	}
	return file, layout, nil
}

// WAVPCM returns a view of the normalized mono samples without copying them.
func WAVPCM(data []byte) ([]byte, error) {
	pcm, _, err := readPCM(data, false)
	return pcm, err
}

// RecordingPCM validates the in-memory transport. Review and ASR inputs
// continue to require 16 kHz, while the microphone can preserve 48 kHz.
func RecordingPCM(data []byte) ([]byte, int, error) {
	return readPCM(data, true)
}

func readPCM(data []byte, capture bool) ([]byte, int, error) {
	layout, err := readWAVLayout(bytes.NewReader(data), int64(len(data)), capture)
	if err != nil {
		return nil, 0, err
	}
	return data[layout.DataOffset : layout.DataOffset+layout.Samples*PCMFrameBytes], layout.Rate, nil
}

func readWAVLayout(input io.ReaderAt, size int64, capture bool) (WAVLayout, error) {
	var header [16]byte
	if size < 44 {
		return WAVLayout{}, errors.New("WAV 文件头无效或文件不完整")
	}
	if _, err := input.ReadAt(header[:12], 0); err != nil {
		return WAVLayout{}, err
	}
	if string(header[:4]) != "RIFF" || string(header[8:12]) != "WAVE" || int64(binary.LittleEndian.Uint32(header[4:8]))+8 != size {
		return WAVLayout{}, errors.New("WAV 文件头无效或文件不完整")
	}
	var layout WAVLayout
	var formatOK bool
	for offset := int64(12); offset < size; {
		if size-offset < 8 {
			return WAVLayout{}, errors.New("WAV 数据块不完整")
		}
		if _, err := input.ReadAt(header[:8], offset); err != nil {
			return WAVLayout{}, err
		}
		length := int64(binary.LittleEndian.Uint32(header[4:8]))
		offset += 8
		padded := length + length%2
		if padded > size-offset {
			return WAVLayout{}, errors.New("WAV 数据块不完整")
		}
		switch string(header[:4]) {
		case "fmt ":
			if length < int64(len(header)) {
				return WAVLayout{}, errors.New("WAV 采样格式无效")
			}
			if _, err := input.ReadAt(header[:], offset); err != nil {
				return WAVLayout{}, err
			}
			rate := binary.LittleEndian.Uint32(header[4:8])
			if binary.LittleEndian.Uint16(header[:2]) != 1 || binary.LittleEndian.Uint16(header[2:4]) != 1 ||
				(rate != PCMRate && (!capture || rate != CaptureRate)) || binary.LittleEndian.Uint32(header[8:12]) != rate*PCMFrameBytes ||
				binary.LittleEndian.Uint16(header[12:14]) != PCMFrameBytes || binary.LittleEndian.Uint16(header[14:16]) != 16 {
				if capture {
					return WAVLayout{}, errors.New("录音必须为 48 或 16 kHz、单声道、16 位 PCM")
				}
				return WAVLayout{}, errors.New("音频必须为 16 kHz、单声道、16 位 PCM WAV")
			}
			layout.Rate = int(rate)
			formatOK = true
		case "data":
			if layout.DataOffset != 0 || length == 0 || length%PCMFrameBytes != 0 {
				return WAVLayout{}, errors.New("WAV 没有有效的单个 PCM 数据块")
			}
			layout.DataOffset, layout.Samples = offset, length/PCMFrameBytes
		}
		offset += padded
	}
	if !formatOK || layout.Samples == 0 {
		return WAVLayout{}, errors.New("WAV 文件没有完整的 PCM 音频样本")
	}
	return layout, nil
}

func WAVHeader(dataBytes uint32) [44]byte {
	return pcmHeader(dataBytes, 1)
}

func StereoWAVHeader(dataBytes uint32) [44]byte {
	return pcmHeader(dataBytes, 2)
}

func pcmHeader(dataBytes uint32, channels uint16) [44]byte {
	var header [44]byte
	copy(header[:4], "RIFF")
	binary.LittleEndian.PutUint32(header[4:8], 36+dataBytes)
	copy(header[8:16], "WAVEfmt ")
	binary.LittleEndian.PutUint32(header[16:20], 16)
	binary.LittleEndian.PutUint16(header[20:22], 1)
	binary.LittleEndian.PutUint16(header[22:24], channels)
	binary.LittleEndian.PutUint32(header[24:28], PCMRate)
	binary.LittleEndian.PutUint32(header[28:32], PCMRate*PCMFrameBytes*uint32(channels))
	binary.LittleEndian.PutUint16(header[32:34], PCMFrameBytes*channels)
	binary.LittleEndian.PutUint16(header[34:36], 16)
	copy(header[36:40], "data")
	binary.LittleEndian.PutUint32(header[40:44], dataBytes)
	return header
}
