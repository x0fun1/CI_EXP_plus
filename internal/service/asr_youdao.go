package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"ci-trainer/internal/media"
)

const (
	youdaoWeight    = "Confucius4-R2T2-Q4_K_M.gguf"
	youdaoProjector = "mmproj-Confucius4-R2T2-Q8_0.gguf"
	youdaoRuntime   = "runtime"
)

type youdaoEngine struct {
	ctx   context.Context
	proc  *youdaoProcess
	audio []byte
}

type youdaoProcess struct {
	url, key, alias string
	cancel          context.CancelFunc
	client          *http.Client
	done            chan struct{}
	waitErr         error // read after done closes
	stderr          diagnosticTail
}

func (e *youdaoEngine) Load(ctx context.Context, dir string) error {
	if e.proc != nil {
		return errors.New("有道 Confucius4-R2T2 已加载")
	}
	var err error
	e.proc, err = startYoudao(e.ctx, ctx, dir)
	return err
}

func youdaoExecutable() string {
	if runtime.GOOS == "windows" {
		return "llama-server.exe"
	}
	return "llama-server"
}

func startYoudao(parent, startup context.Context, dir string) (*youdaoProcess, error) {
	if err := startup.Err(); err != nil {
		return nil, err
	}
	binary := filepath.Join(dir, youdaoRuntime, youdaoExecutable())
	for _, file := range []string{binary, filepath.Join(dir, youdaoWeight), filepath.Join(dir, youdaoProjector)} {
		if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, fmt.Errorf("有道模型安装不完整: %s", filepath.Base(file))
		}
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("为有道模型分配本地端口: %w", err)
	}
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	var secret [32]byte
	_, _ = rand.Read(secret[:])
	ctx, cancel := context.WithCancel(parent)
	p := &youdaoProcess{
		url: "http://127.0.0.1:" + port, key: hex.EncodeToString(secret[:16]), alias: youdaoID + "-" + hex.EncodeToString(secret[16:]),
		cancel: cancel, done: make(chan struct{}),
		client: &http.Client{
			// This connection carries audio and must stay on loopback even when
			// the application's downloads use a system HTTP proxy.
			Transport:     &http.Transport{DialContext: (&net.Dialer{Timeout: 2 * time.Second}).DialContext, MaxIdleConnsPerHost: 1},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	deviceThreads := strconv.Itoa(min(4, runtime.GOMAXPROCS(0)))
	cmd := media.Command(ctx, binary, "--host", "127.0.0.1", "--port", port, "--api-key", p.key, "--alias", p.alias,
		"-m", youdaoWeight, "--mmproj", youdaoProjector, "--device", "none", "-ngl", "0", "--no-mmproj-offload",
		"-t", deviceThreads, "-c", "4096", "-np", "1", "--no-ui", "--no-warmup", "-lv", "2")
	// Relative weights avoid native path encoding differences on Windows.
	cmd.Dir = dir
	cmd.Stderr = &p.stderr
	cmd.WaitDelay = 3 * time.Second
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		name = strings.ToUpper(name)
		if !strings.HasPrefix(name, "LLAMA_") && !strings.HasPrefix(name, "GGML_") && !strings.HasPrefix(name, "MTMD_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	_ = listener.Close()
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("启动有道 CPU 运行时: %w", err)
	}
	go func() {
		p.waitErr = cmd.Wait()
		close(p.done)
	}()
	deadline, end := context.WithTimeout(startup, 2*time.Minute)
	defer end()
	if err := p.waitReady(deadline); err != nil {
		p.close()
		return nil, err
	}
	return p, nil
}

func (p *youdaoProcess) waitReady(ctx context.Context) error {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return p.failure("等待有道 CPU 运行时就绪", ctx.Err())
		case <-p.done:
			var exit *exec.ExitError
			if runtime.GOOS == "windows" && errors.As(p.waitErr, &exit) && uint32(exit.ExitCode()) == 0xc0000135 {
				return errors.New("有道运行时缺少系统组件，请安装与系统架构匹配的 Microsoft Visual C++ 运行库后重试")
			}
			return p.failure("有道 CPU 运行时未能加载模型", p.waitErr)
		case <-ticker.C:
			poll, cancel := context.WithTimeout(ctx, time.Second)
			var models struct {
				Data []struct{ ID string } `json:"data"`
			}
			err := p.request(poll, http.MethodGet, "/v1/models", nil, &models)
			cancel()
			if err == nil {
				for _, m := range models.Data {
					// Match the alias of this particular child, even if another
					// process bound the selected port before it started.
					if m.ID == p.alias {
						return nil
					}
				}
			}
		}
	}
}

func (p *youdaoProcess) request(ctx context.Context, method, path string, body io.Reader, response any) error {
	req, err := http.NewRequestWithContext(ctx, method, p.url+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		var payload struct{ Error struct{ Message string } }
		_ = json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&payload)
		return fmt.Errorf("本地识别服务返回 HTTP %d: %s", res.StatusCode, payload.Error.Message)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(response)
}

func (p *youdaoProcess) failure(message string, err error) error {
	if details := p.stderr.message(); details != "" {
		return fmt.Errorf("%s: %s", message, details)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", message, err)
	}
	return errors.New(message)
}

func (e *youdaoEngine) Transcribe(ctx context.Context, clip reviewClip) (string, error) {
	if e.proc == nil {
		return "", errors.New("有道 Confucius4-R2T2 尚未加载")
	}
	// Bound the audio encoder's memory and prompt size. Each request stays
	// within the current source or interpretation cut, so roles cannot mix.
	const chunkSamples = 30 * media.PCMRate
	var parts []string
	for start := int64(0); start < clip.span.Samples; start += chunkSamples {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		size := media.PCMFrameBytes * min(int64(chunkSamples), clip.span.Samples-start)
		header := media.WAVHeader(uint32(size))
		needed := int(size) + len(header)
		if cap(e.audio) < needed {
			e.audio = make([]byte, needed)
		}
		audio := e.audio[:needed]
		copy(audio, header[:])
		if _, err := clip.pcm.ReadAt(audio[len(header):], media.PCMFrameBytes*start); err != nil {
			return "", err
		}
		deadline, cancel := context.WithTimeout(ctx, 3*time.Minute)
		text, err := e.proc.transcribe(deadline, audio)
		cancel()
		if err != nil {
			return "", err
		}
		if text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, " "), nil
}

type youdaoAudio struct {
	Data   []byte `json:"data"` // encoding/json encodes this as base64
	Format string `json:"format"`
}

type youdaoContent struct {
	Type  string      `json:"type"`
	Audio youdaoAudio `json:"input_audio"`
}

type youdaoMessage struct {
	Role    string          `json:"role"`
	Content []youdaoContent `json:"content"`
}

func (p *youdaoProcess) transcribe(ctx context.Context, wav []byte) (string, error) {
	input, err := json.Marshal(struct {
		Model       string          `json:"model"`
		Messages    []youdaoMessage `json:"messages"`
		Temperature float64         `json:"temperature"`
		MaxTokens   int             `json:"max_tokens"`
	}{Model: p.alias, Messages: []youdaoMessage{{Role: "user", Content: []youdaoContent{{Type: "input_audio", Audio: youdaoAudio{Data: wav, Format: "wav"}}}}}, MaxTokens: 768})
	if err != nil {
		return "", err
	}
	var result struct {
		Choices []struct {
			Message      struct{ Content string }
			FinishReason string `json:"finish_reason"`
		}
	}
	if err := p.request(ctx, http.MethodPost, "/v1/chat/completions", bytes.NewReader(input), &result); err != nil {
		select {
		case <-p.done:
			return "", p.failure("有道 CPU 运行时退出", err)
		default:
			return "", err
		}
	}
	if len(result.Choices) != 1 || result.Choices[0].FinishReason != "stop" {
		return "", errors.New("有道模型返回的识别结果不完整")
	}
	text := result.Choices[0].Message.Content
	if _, transcript, ok := strings.Cut(text, "<asr_text>"); ok {
		text = transcript
	}
	return strings.TrimSpace(text), nil
}

func (p *youdaoProcess) close() {
	p.cancel()
	p.client.CloseIdleConnections()
	<-p.done
}

func (e *youdaoEngine) Close() error {
	if e.proc != nil {
		e.proc.close()
		e.proc = nil
	}
	return nil
}
