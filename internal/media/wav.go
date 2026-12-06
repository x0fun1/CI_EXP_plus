package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

// WAVPCM returns the samples of a mono 16 kHz WAV file without copying them.
// Extra RIFF chunks (such as the LIST metadata written by FFmpeg) are allowed.
func WAVPCM(data []byte) ([]byte, error) {
	if len(data) < 44 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" ||
		uint64(binary.LittleEndian.Uint32(data[4:8]))+8 != uint64(len(data)) {
		return nil, errors.New("WAV 文件头无效或文件不完整")
	}
	var samples []byte
	validFormat := false
	for offset := 12; offset < len(data); {
		if len(data)-offset < 8 {
			return nil, errors.New("WAV 数据块无效")
		}
		name := data[offset : offset+4]
		size := uint64(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		offset += 8
		if size+size%2 > uint64(len(data)-offset) {
			return nil, errors.New("WAV 数据块不完整")
		}
		chunk := data[offset : offset+int(size)]
		switch {
		case bytes.Equal(name, []byte("fmt ")):
			if len(chunk) < 16 || binary.LittleEndian.Uint16(chunk[0:2]) != 1 ||
				binary.LittleEndian.Uint16(chunk[2:4]) != 1 || binary.LittleEndian.Uint32(chunk[4:8]) != 16000 ||
				binary.LittleEndian.Uint32(chunk[8:12]) != 32000 || binary.LittleEndian.Uint16(chunk[12:14]) != 2 ||
				binary.LittleEndian.Uint16(chunk[14:16]) != 16 {
				return nil, errors.New("录音必须为 16 kHz、单声道、16 位 PCM WAV")
			}
			validFormat = true
		case bytes.Equal(name, []byte("data")):
			if samples != nil {
				return nil, errors.New("WAV 文件含有多个音频数据块")
			}
			samples = chunk
		}
		offset += int(size + size%2)
	}
	if !validFormat || len(samples) == 0 || len(samples)%2 != 0 {
		return nil, fmt.Errorf("WAV 文件没有完整的 PCM 音频样本")
	}
	return samples, nil
}
