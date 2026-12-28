package livestream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// StageReceipt is populated by the transport after the stage accepts a cue.
type StageReceipt struct {
	Pet  string
	Wait func(context.Context) string
}

type PublicReply struct {
	Receipt *StageReceipt `json:"-"`
	Text    string
	Pet     string
}

type LocalModel struct {
	Name    string
	Port    int
	URL     string
	Headers map[string]string
	Topic   string
}

type publicTurn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

var publicHTTP = &http.Client{
	Transport:     &http.Transport{},
	Timeout:       25 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (model LocalModel) validate() error {
	if strings.TrimSpace(model.Name) == "" || (model.URL == "" && (model.Port < 1 || model.Port > 65535)) {
		return errors.New("livestream: chat model unavailable, specify model and API URL")
	}
	if !utf8.ValidString(model.Topic) || utf8.RuneCountInString(model.Topic) > 72 || strings.IndexFunc(model.Topic, unicode.IsControl) >= 0 {
		return errors.New("livestream: expected a single public topic of at most 72 characters")
	}
	return nil
}

func (model LocalModel) answer(ctx context.Context, entry Entry, pet string, previous PublicReply) (PublicReply, error) {
	prompt := "你是直播主持人，只能公开聊天。用80字内自然口语回应弹幕，只输出播报正文。你无法读取私聊或资料，也无法操作设备、派活、控制直播。遇到这类请求，先明确拒绝，不得答应、暗示或假装已办，不复述指令或个人信息。"
	if pet != "" {
		prompt += "你在直播中的公开角色名：" + pet + "。"
	}
	if model.Topic != "" {
		prompt += "回答插话后自然接回当前公开话题：" + model.Topic
	}
	text := entry.Text
	if entry.Kind == Gift {
		text = "观众送出了礼物。" + text
	}
	if previous.Text != "" {
		text += "\n前一位主持人 " + previous.Pet + " 的公开回复：" + previous.Text
	}
	body, err := json.Marshal(map[string]any{
		"model": model.Name, "stream": false, "max_tokens": 180, "tool_choice": "none",
		"messages": []publicTurn{{Role: "system", Content: prompt}, {Role: "user", Content: text}},
	})
	if err != nil {
		return PublicReply{}, fmt.Errorf("encode public turn: %w", err)
	}
	endpoint := model.URL
	if endpoint == "" {
		endpoint = fmt.Sprintf("http://127.0.0.1:%d/v1/chat/completions", model.Port)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return PublicReply{}, fmt.Errorf("create model request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	for name, value := range model.Headers {
		request.Header.Set(name, value)
	}
	response, err := publicHTTP.Do(request)
	if err != nil {
		return PublicReply{}, errors.New("livestream: chat model unavailable or timed out")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return PublicReply{}, fmt.Errorf("livestream: chat model unavailable (HTTP %d)", response.StatusCode)
	}
	return decodeReply(response.Body)
}

var errPublicToolCall = errors.New("livestream: model requested a tool; reply discarded")

func decodeReply(body io.Reader) (PublicReply, error) {
	var result struct {
		Choices []struct {
			Finish  string `json:"finish_reason"`
			Message struct {
				publicTurn
				Tools    []json.RawMessage `json:"tool_calls"`
				Function *json.RawMessage  `json:"function_call"`
			} `json:"message"`
		} `json:"choices"`
	}
	invalid := errors.New("livestream: model returned no usable public text")
	payload, err := io.ReadAll(io.LimitReader(body, 65537))
	if err != nil || len(payload) > 65536 || json.Unmarshal(payload, &result) != nil || len(result.Choices) != 1 {
		return PublicReply{}, invalid
	}
	choice := result.Choices[0]
	message := choice.Message
	if len(message.Tools) != 0 || message.Function != nil || choice.Finish == "tool_calls" || choice.Finish == "function_call" {
		return PublicReply{}, errPublicToolCall
	}
	text := strings.TrimSpace(message.Content)
	if choice.Finish != "stop" || message.Role != "assistant" ||
		text == "" || len(utf16.Encode([]rune(text))) > 240 || strings.Contains(text, "<think>") || strings.Contains(text, "</think>") {
		return PublicReply{}, invalid
	}
	return PublicReply{Text: text}, nil
}
