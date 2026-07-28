package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

var sendClient = http.Client{
	Timeout: time.Second * 10,
}

type FeishuBotResponse struct {
	StatusCode int    `json:"StatusCode"`
	Code       int    `json:"code"`
	Msg        string `json:"msg"`
}

// RobotSpeak 通过飞书机器人发言
func RobotSpeak(webhookURL, msg string) error {
	if strings.TrimSpace(webhookURL) == "" {
		return errors.New("empty feishu webhook url")
	}

	var params = map[string]interface{}{
		"msg_type": "text",
		"content": map[string]string{
			"text": "预约 " + msg,
		},
	}

	var jsonBytes, _ = json.Marshal(params)
	req, err := http.NewRequest("POST", webhookURL, bytes.NewReader(jsonBytes))
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/json")
	res, err := sendClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	ret, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}

	var botResp FeishuBotResponse
	if err := json.Unmarshal(ret, &botResp); err != nil {
		return errors.New("api err:" + string(ret))
	}

	if botResp.StatusCode != 0 && botResp.Code != 0 {
		err = errors.New("api err:" + string(ret))
		return err
	}

	return nil
}
