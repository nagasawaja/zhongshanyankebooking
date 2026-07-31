package main

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"testing"
)

func TestNewDoctorInfoRequest(t *testing.T) {
	cfg := AppConfig{
		MPSessionID: "test-session",
		DeptID:      "650",
	}

	req, err := newDoctorInfoRequest(cfg)
	if err != nil {
		t.Fatalf("newDoctorInfoRequest() error = %v", err)
	}
	if req.Method != http.MethodPost {
		t.Fatalf("method = %q, want POST", req.Method)
	}
	if req.URL.String() != DoctorInfoURL {
		t.Fatalf("URL = %q, want %q", req.URL.String(), DoctorInfoURL)
	}
	if got := req.Header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	if got := req.Header.Get("mp-sessionid"); got != cfg.MPSessionID {
		t.Fatalf("mp-sessionid = %q, want %q", got, cfg.MPSessionID)
	}
	if got := req.Header.Get("Referer"); got != DoctorInfoReferer {
		t.Fatalf("Referer = %q, want %q", got, DoctorInfoReferer)
	}

	body, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("read request body: %v", err)
	}
	var payload DoctorInfoRequest
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("unmarshal request body: %v", err)
	}
	if payload.DeptID != "650" ||
		payload.DoctorID != "" ||
		payload.DoctorType != "" ||
		payload.Query != "" ||
		payload.QueryType != 1 {
		t.Fatalf("unexpected request payload: %+v", payload)
	}
}

func TestFlexibleIntSupportsStringAndNumber(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want FlexibleInt
	}{
		{name: "string", raw: `"32"`, want: 32},
		{name: "number", raw: `7`, want: 7},
		{name: "empty string", raw: `""`, want: 0},
		{name: "null", raw: `null`, want: 0},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var got FlexibleInt
			if err := json.Unmarshal([]byte(test.raw), &got); err != nil {
				t.Fatalf("UnmarshalJSON() error = %v", err)
			}
			if got != test.want {
				t.Fatalf("value = %d, want %d", got, test.want)
			}
		})
	}
}

func TestCollectAvailableAppointmentsFiltersDepartment(t *testing.T) {
	const body = `{
		"obj": [{
			"doctorName": "翼状胬肉专科",
			"doctorId": "11312",
			"deptName": "翼状胬肉门诊",
			"title": "",
			"regInfos": [{
				"doctorId": "11312",
				"doctorTitle": "",
				"doctorName": "翼状胬肉专科",
				"deptId": "10116",
				"timeInfos": [{
					"regDate": "2026-07-29",
					"regWeekDay": "星期三",
					"details": [{
						"timeName": "下午",
						"timeId": "1",
						"regLeaveCount": "0",
						"treatFee": "2500",
						"registerTypeName": "专科"
					}]
				}, {
					"regDate": "2026-07-30",
					"regWeekDay": "星期四",
					"details": [{
						"timeName": "下午",
						"timeId": "1",
						"regLeaveCount": 7,
						"treatFee": "2500",
						"registerTypeName": "专科"
					}]
				}, {
					"regDate": "2026-08-03",
					"regWeekDay": "星期一",
					"details": [{
						"timeName": "上午",
						"timeId": "0",
						"regLeaveCount": 32,
						"treatFee": 2500,
						"registerTypeName": "专科"
					}]
				}]
			}, {
				"doctorId": "11312",
				"doctorName": "翼状胬肉专科",
				"deptId": "650",
				"timeInfos": [{
					"regDate": "2026-08-04",
					"details": [{
						"timeName": "上午",
						"timeId": "0",
						"regLeaveCount": 99,
						"treatFee": "2500"
					}]
				}]
			}]
		}],
		"state": "ok"
	}`

	var result DoctorInfoResponse
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}

	appointments, candidateDoctors := collectAvailableAppointments(result, "10116")
	if candidateDoctors != 1 {
		t.Fatalf("candidateDoctors = %d, want 1", candidateDoctors)
	}
	if len(appointments) != 2 {
		t.Fatalf("len(appointments) = %d, want 2: %+v", len(appointments), appointments)
	}
	if appointments[0].RegLeaveCount != 7 || appointments[1].RegLeaveCount != 32 {
		t.Fatalf("unexpected remaining counts: %+v", appointments)
	}
	if appointments[0].TreatFeeInCents != 2500 || appointments[1].TreatFeeInCents != 2500 {
		t.Fatalf("unexpected fees: %+v", appointments)
	}
	for _, appointment := range appointments {
		if appointment.DeptID != "10116" {
			t.Fatalf("appointment from wrong department: %+v", appointment)
		}
	}
}

func TestMatchesNotificationFilter(t *testing.T) {
	appointment := AvailableAppointment{
		DoctorName:      "张三",
		DoctorTitle:     "主任医师",
		DeptName:        "小儿综合",
		RegDate:         "2026-08-03",
		RegWeekDay:      "星期一",
		TimeName:        "下午",
		RegisterType:    "专家",
		TreatFeeInCents: 2500,
		RegLeaveCount:   7,
	}

	tests := []struct {
		name    string
		pattern string
		want    bool
	}{
		{name: "empty skips filtering", pattern: "", want: true},
		{name: "matches doctor or time", pattern: "李四|下午", want: true},
		{name: "matches fee", pattern: "25\\.00", want: true},
		{name: "does not match", pattern: "李四|上午", want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			re, err := (AppConfig{NotificationFilterRegex: test.pattern}).notificationFilterRegexp()
			if err != nil {
				t.Fatalf("notificationFilterRegexp() error = %v", err)
			}
			if got := matchesNotificationFilter(re, appointment); got != test.want {
				t.Fatalf("matchesNotificationFilter() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestNotificationFilterRegexpRejectsInvalidPattern(t *testing.T) {
	if _, err := (AppConfig{NotificationFilterRegex: "("}).notificationFilterRegexp(); err == nil {
		t.Fatal("notificationFilterRegexp() accepted an invalid pattern")
	}
}

func TestIsSessionExpired(t *testing.T) {
	if !isSessionExpired(DoctorInfoResponse{
		State:  "fail",
		ErrMsg: "登录信息已过期,请重新登录",
	}) {
		t.Fatal("known expired-session response was not recognized")
	}

	if isSessionExpired(DoctorInfoResponse{
		State:  "fail",
		ErrMsg: "系统繁忙",
	}) {
		t.Fatal("unrelated API failure was treated as an expired session")
	}

	if isSessionExpired(DoctorInfoResponse{
		State: "ok",
	}) {
		t.Fatal("successful response was treated as an expired session")
	}
}

func TestClearMPSessionPreservesOtherConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	store := &ConfigStore{
		path: path,
		cfg: AppConfig{
			MPSessionID:             "test-session",
			FeishuWebhookURL:        "https://example.invalid/webhook",
			DeptID:                  "650",
			IntervalSeconds:         30,
			NotificationFilterRegex: "张三|上午",
			Remark:                  "keep me",
		},
	}

	if err := store.ClearMPSession(); err != nil {
		t.Fatalf("ClearMPSession() error = %v", err)
	}
	got := store.Get()
	if got.MPSessionID != "" {
		t.Fatalf("MPSessionID = %q, want empty", got.MPSessionID)
	}
	if got.FeishuWebhookURL != "https://example.invalid/webhook" ||
		got.DeptID != "650" ||
		got.NotificationFilterRegex != "张三|上午" ||
		got.Remark != "keep me" {
		t.Fatalf("other config changed unexpectedly: %+v", got)
	}

	reloaded, err := loadConfigFile(path)
	if err != nil {
		t.Fatalf("loadConfigFile() error = %v", err)
	}
	if reloaded.MPSessionID != "" || reloaded.NotificationFilterRegex != "张三|上午" || reloaded.Remark != "keep me" {
		t.Fatalf("persisted config = %+v", reloaded)
	}
}
