package service

import (
	"path"
	"runtime"
)

const (
	senseVoiceRelease = "sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2025-09-09"
	senseVoiceMirror  = "https://hf-mirror.com/csukuangfj/" + senseVoiceRelease + "/resolve/355f4d4884d8afd08aef04b9007a8556d7b463b2/"
	youdaoOfficial    = "https://huggingface.co/netease-youdao/Confucius4-R2T2-GGUF/resolve/86ff0251cb9f456b63aeef5f80137f104e22869a/"
	youdaoMirror      = "https://modelscope.cn/models/netease-youdao/Confucius4-R2T2-GGUF/resolve/2ba549d4ba1fd99a8b7946107f580c15ed8d7900/"
	llamaRelease      = "b13024"
)

func asrPackages() []asrPackage {
	senseVoice := asrPackage{
		ID: senseVoiceID, Name: "SenseVoice-Small",
		Description: "轻量快速，适合日常复盘。安装约 240 MB，识别时建议预留约 1 GB 内存。",
		Files: []asrDownloadFile{{
			Name: senseVoiceRelease + ".tar.bz2", Archive: "tar.bz2",
			DefaultURL: "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/" + senseVoiceRelease + ".tar.bz2",
			Size:       165783878, SHA256: "7305f7905bfcf77fa0b39388a313f3da35c68d971661a65475b56fb2162c8e63",
			Contents: []string{"model.int8.onnx", "tokens.txt"},
		}},
		MirrorFiles: []asrDownloadFile{
			{Name: "model.int8.onnx", DefaultURL: senseVoiceMirror + "model.int8.onnx", Size: 237115547, SHA256: "12ca1a2ae7ecf3e0019ef2822307ee0b5cadc9196569e379b4c4026f8205276d"},
			{Name: "tokens.txt", DefaultURL: senseVoiceMirror + "tokens.txt", Size: 315894, SHA256: "f449eb28dc567533d7fa59be34e2abca8784f771850c78a47fb731a31429a1dc"},
		},
		Required: []string{"model.int8.onnx", "tokens.txt"},
	}
	youdao := asrPackage{
		ID: youdaoID, Name: "网易有道 Confucius4-R2T2",
		Description: "2B 量化模型，适合细致复盘。安装约 1.5 GB，识别时建议预留至少 3 GB 内存。",
		Files: []asrDownloadFile{
			{Name: youdaoWeight, DefaultURL: youdaoOfficial + youdaoWeight, MirrorURL: youdaoMirror + youdaoWeight,
				Size: 1107404736, SHA256: "fa3cb46c8c3a66a58812b9098ba6e96a0266d4e8c9b3cf5ba34432fd2f9f6466"},
			{Name: youdaoProjector, DefaultURL: youdaoOfficial + youdaoProjector, MirrorURL: youdaoMirror + youdaoProjector,
				Size: 348336544, SHA256: "8dc2c67e6a0484114928142d098db7ad94ae9f34c78948ef9d37a9678418cb65"},
		},
		Required: []string{youdaoWeight, youdaoProjector},
	}
	runtimeFile, required := youdaoRuntimePackage(runtime.GOOS, runtime.GOARCH)
	if runtimeFile.Name == "" {
		youdao.Unsupported = "当前操作系统或处理器架构没有可用的有道 CPU 运行时"
	} else {
		// Download the small platform-specific executable first, so the user learns
		// about blocked runtime downloads before fetching the large weights.
		youdao.Files = append([]asrDownloadFile{runtimeFile}, youdao.Files...)
		for _, file := range required {
			youdao.Required = append(youdao.Required, path.Join(youdaoRuntime, file))
		}
	}
	return []asrPackage{senseVoice, youdao}
}

func youdaoRuntimePackage(system, arch string) (asrDownloadFile, []string) {
	var file asrDownloadFile
	var platform string
	var required []string
	switch system {
	case "windows":
		file.Archive = "zip"
		file.Contents = []string{"llama-server.exe", "llama-server-impl.dll", "llama-common.dll", "llama.dll", "mtmd.dll", "ggml.dll", "ggml-base.dll", "ggml-rpc.dll", "ggml-cpu*.dll", "libomp.dll", "LICENSE*"}
		required = []string{"llama-server.exe", "llama-server-impl.dll", "llama-common.dll", "llama.dll", "mtmd.dll", "ggml.dll", "ggml-base.dll", "libomp.dll"}
		switch arch {
		case "amd64":
			platform = "win-cpu-x64"
			file.Size, file.SHA256 = 25631335, "d081e58e8c7428774e6bb512cc0c68f35bb274c145e49186369edb1ddba7364a"
			required = append(required, "ggml-cpu-x64.dll")
		case "arm64":
			platform = "win-cpu-arm64"
			file.Size, file.SHA256 = 13560993, "b4a9bcc8ccee512fbdb115d9e3ae263d7530ef7a823f2f5a1292d31de9862be9"
			required = append(required, "ggml-cpu.dll")
		}
	case "linux":
		file.Archive = "tar.gz"
		file.Contents = []string{"llama-server", "libllama-server-impl.so*", "libllama.so*", "libllama-common.so*", "libmtmd.so*", "libggml*.so*", "LICENSE*"}
		required = []string{"llama-server", "libllama-server-impl.so", "libllama.so.1", "libllama-common.so.1", "libmtmd.so.1", "libggml.so.1", "libggml-base.so.1"}
		switch arch {
		case "amd64":
			platform = "ubuntu-x64"
			file.Size, file.SHA256 = 23818051, "a0a13d30a81bd6ed7d801f11567c6768a4b91eed237ea513b6cebabbf3520a46"
			required = append(required, "libggml-cpu-x64.so")
		case "arm64":
			platform = "ubuntu-arm64"
			file.Size, file.SHA256 = 19360947, "9b3db26eadaec0cb7d8abfb03516deaffdd43c733e5981023d803f3cfa13ac73"
		}
	case "darwin":
		file.Archive = "tar.gz"
		file.Contents = []string{"llama-server", "libllama-server-impl*.dylib", "libllama.*dylib", "libllama-common.*dylib", "libmtmd*.dylib", "libggml*.dylib", "LICENSE*"}
		required = []string{"llama-server", "libllama-server-impl.dylib", "libllama.1.dylib", "libllama-common.1.dylib", "libmtmd.1.dylib", "libggml.1.dylib", "libggml-base.1.dylib", "libggml-cpu.1.dylib", "libggml-blas.1.dylib"}
		switch arch {
		case "amd64":
			platform = "macos-x64"
			file.Size, file.SHA256 = 12802884, "3ac777f28aac1515af52f1bbd45fb5015dd76b725beedc0f047d733c5f3b0cba"
		case "arm64":
			platform = "macos-arm64"
			file.Size, file.SHA256 = 17089101, "275b536fe986487c7f69520e4f1e7296069da98a462576ff74ea340c4ab42ad1"
			required = append(required, "libggml-metal.1.dylib")
		}
	}
	if platform == "" {
		return asrDownloadFile{}, nil
	}
	file.Name = "llama-" + llamaRelease + "-bin-" + platform + "." + file.Archive
	file.DefaultURL = "https://github.com/ggml-org/llama.cpp/releases/download/" + llamaRelease + "/" + file.Name
	file.Prefix = youdaoRuntime
	return file, required
}
