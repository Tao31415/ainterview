package model

import (
	"context"
	"errors"
	"net"
	"strings"

	"github.com/openai/openai-go"
	"github.com/openai/openai-go/option"

	"github.com/Tao31415/ainterview/core/internal/audio"
	"github.com/Tao31415/ainterview/core/internal/config"
)

// ErrEmptyReply means a completed stream contained no visible reply.
var ErrEmptyReply = errors.New("empty chat reply")

// A preflight is one user-authorized request. Adapters with automatic
// retries must distinguish it from regular conversation and scoring.
type providerCheckKey struct{}

func checkOptions(ctx context.Context) []option.RequestOption {
	if ctx.Value(providerCheckKey{}) == true {
		return []option.RequestOption{option.WithMaxRetries(0)}
	}
	return loopbackOptions(ctx)
}

// Check runs only the selected adapter. A silent sample can legitimately
// produce an empty transcript. A chat reply or a PCM stream cannot be empty.
// Only locally defined messages are returned to the browser.
func (p *Providers) Check(ctx context.Context, kind string) string {
	cfg := p.config
	if cfg == nil {
		return "尚未加载模型配置"
	}
	var address, key string
	switch kind {
	case "llm":
		if strings.TrimSpace(cfg.LLM.Model) == "" {
			return "请填写对话模型名称（Model）并保存"
		}
		address, key = cfg.LLM.BaseURL, cfg.LLM.APIKey
	case "asr":
		address, key = cfg.ASR.BaseURL, cfg.ASR.APIKey
	case "tts":
		address, key = cfg.TTS.BaseURL, cfg.TTS.APIKey
	default:
		return "不支持此项检查"
	}
	if address == "" && strings.TrimSpace(key) == "" {
		return "请填写本地服务地址或服务商 API Key 并保存"
	}
	if address != "" && !config.ValidBaseURL(address) {
		return "请修正服务地址（Base URL）并保存"
	}
	ctx = context.WithValue(ctx, providerCheckKey{}, true)
	var err error
	switch kind {
	case "llm":
		received := false
		err = p.LLM.StreamChat(ctx, "Reply with OK.", []Message{{Role: "user", Content: "Connection check"}}, func(delta string) error {
			if strings.TrimSpace(delta) != "" {
				received = true
			}
			return ctx.Err()
		})
		if err == nil && !received {
			err = ErrEmptyReply
		}
	case "asr":
		rate := cfg.VAD.SampleRate
		if rate <= 0 {
			rate = 16000
		}
		_, err = p.ASR.Transcribe(ctx, audio.EncodeWAV(make([]byte, rate*2), rate))
	case "tts":
		var size int
		if streaming, ok := p.TTS.(StreamingTTS); ok {
			err = streaming.StreamSynthesize(ctx, "你好", func(chunk []byte) error {
				size += len(chunk)
				return ctx.Err()
			})
		} else {
			var pcm []byte
			pcm, err = p.TTS.Synthesize(ctx, "你好")
			size = len(pcm)
		}
		if err == nil && (size == 0 || size%2 != 0) {
			err = ErrExpectedPCM
		}
	}
	if err != nil {
		return FailureMessage(err)
	}
	return ""
}

// FailureMessage never includes raw provider errors, request URLs, or
// response bodies. They may repeat credentials or personal data.
func FailureMessage(err error) string {
	var sdk *openai.Error
	var native *providerHTTPError
	var network net.Error
	var status int
	switch {
	case errors.Is(err, ErrEmptyReply):
		return "未收到回复，请检查模型名称和流式协议"
	case errors.Is(err, ErrExpectedPCM):
		return "未收到有效的 PCM 音频，请检查音色和输出格式"
	case errors.Is(err, context.DeadlineExceeded):
		return "请求超时，请检查网络和服务地址后重试"
	case errors.As(err, &sdk):
		status = sdk.StatusCode
	case errors.As(err, &native):
		status = native.status
	case errors.As(err, &network):
		return "无法连接模型服务，请检查网络和服务地址"
	}
	switch status {
	case 401, 403:
		return "认证未通过，请检查 API Key 和模型访问权限"
	case 402, 429:
		return "服务额度不足或请求过多，请检查额度或稍后重试"
	case 404:
		return "未找到服务或模型，请检查地址和模型名称"
	case 400, 422:
		return "服务拒绝了请求，请检查模型名称和参数"
	}
	if status >= 500 {
		return "模型服务暂不可用，请稍后重试"
	}
	return "请求失败，请检查服务商配置和响应格式后重试"
}
