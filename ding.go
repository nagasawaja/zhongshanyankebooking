package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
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
func RobotSpeak(webhookURL, secret, msg string) error {
	if strings.TrimSpace(webhookURL) == "" {
		return errors.New("empty feishu webhook url")
	}
	if strings.TrimSpace(secret) == "" {
		return errors.New("empty feishu secret")
	}

	timestamp := fmt.Sprintf("%d", time.Now().Unix())
	sign, err := generateFeishuSign(timestamp, secret)
	if err != nil {
		return err
	}

	var params = map[string]interface{}{
		"timestamp": timestamp,
		"sign":      sign,
		"msg_type":  "text",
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

func generateFeishuSign(timestamp, secret string) (string, error) {
	stringToSign := timestamp + "\n" + secret
	mac := hmac.New(func() hash.Hash { return sha256.New() }, []byte(stringToSign))
	if _, err := mac.Write(nil); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(mac.Sum(nil)), nil
}
