package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const DefaultIntervalSeconds = 30 // 默认每 30 秒执行一次
const NotifyCooldown = 30 * time.Minute
const HighFeeNotifyCooldown = 12 * time.Hour
const ConfigFilePath = "config.json"
const AdminListenAddr = "127.0.0.1:8080"
const DoctorInfoURL = "https://minip.gzzoc.org.cn/mp-api/wax/api/doctor/getDoctorInfo"
const DoctorInfoReferer = "https://servicewechat.com/wx7fba9e17ca18282f/26/page-frame.html"
const DoctorInfoUserAgent = "Mozilla/5.0 (iPhone; CPU iPhone OS 26_5_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 MicroMessenger/8.0.75(0x18004b47) NetType/WIFI Language/zh_CN"

var lastNotifyAtBySlot = map[string]time.Time{}

var doctorInfoClient = &http.Client{
	Timeout: 20 * time.Second,
}

type AppConfig struct {
	MPSessionID             string
	FeishuWebhookURL        string
	DeptID                  string
	IntervalSeconds         int
	NotificationFilterRegex string
	Remark                  string
}

type DoctorInfoRequest struct {
	DeptID     string `json:"deptId"`
	DoctorID   string `json:"doctorId"`
	DoctorType string `json:"doctorType"`
	Query      string `json:"query"`
	QueryType  int    `json:"queryType"`
}

type DoctorInfoResponse struct {
	Obj    []MPDoctor `json:"obj"`
	State  string     `json:"state"`
	ErrMsg string     `json:"errMsg"`
}

type MPDoctor struct {
	DoctorName string      `json:"doctorName"`
	DoctorID   string      `json:"doctorId"`
	DeptName   string      `json:"deptName"`
	Title      string      `json:"title"`
	RegInfos   []MPRegInfo `json:"regInfos"`
}

type MPRegInfo struct {
	DoctorID    string       `json:"doctorId"`
	DoctorTitle string       `json:"doctorTitle"`
	DoctorName  string       `json:"doctorName"`
	DeptID      string       `json:"deptId"`
	TimeInfos   []MPTimeInfo `json:"timeInfos"`
}

type MPTimeInfo struct {
	RegDate    string     `json:"regDate"`
	RegWeekDay string     `json:"regWeekDay"`
	Details    []MPDetail `json:"details"`
}

type MPDetail struct {
	TimeName         string      `json:"timeName"`
	TimeID           string      `json:"timeId"`
	RegLeaveCount    FlexibleInt `json:"regLeaveCount"`
	TreatFee         FlexibleInt `json:"treatFee"`
	RegisterTypeName string      `json:"registerTypeName"`
}

type FlexibleInt int

func (v *FlexibleInt) UnmarshalJSON(data []byte) error {
	raw := strings.TrimSpace(string(data))
	if raw == "" || raw == "null" {
		*v = 0
		return nil
	}

	if strings.HasPrefix(raw, `"`) {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		raw = strings.TrimSpace(text)
	}
	if raw == "" {
		*v = 0
		return nil
	}

	value, err := strconv.Atoi(raw)
	if err != nil {
		return fmt.Errorf("invalid integer %q: %w", raw, err)
	}
	*v = FlexibleInt(value)
	return nil
}

type AvailableAppointment struct {
	DoctorID        string
	DoctorName      string
	DoctorTitle     string
	DeptID          string
	DeptName        string
	RegDate         string
	RegWeekDay      string
	TimeID          string
	TimeName        string
	RegisterType    string
	TreatFeeInCents int
	RegLeaveCount   int
}

type RequestStats struct {
	Doctors          int
	CandidateDoctors int
	AvailableSlots   int
	NotifySent       int
	NotifyFailed     int
	CooldownSkipped  int
}

func main() {
	log.SetOutput(newLogOutput(os.Stdout, recentLogs))

	store, err := NewConfigStore(ConfigFilePath)
	if err != nil {
		log.Fatalf("fn=main step=NewConfigStore file=%s err=%v", ConfigFilePath, err)
	}

	go func() {
		if err := StartAdminServer(AdminListenAddr, store); err != nil {
			log.Fatalf("fn=main component=admin_server addr=http://%s err=%v", AdminListenAddr, err)
		}
	}()

	// 启动时先执行一次
	doRequest(store, store.Get())

	for {
		cfg := store.Get()
		interval := cfg.IntervalDuration()
		time.Sleep(interval)
		doRequest(store, store.Get())
	}
}

func doRequest(store *ConfigStore, cfg AppConfig) {
	if err := cfg.Validate(); err != nil {
		log.Printf("type=appointment event=skip deptId=%s reason=%q", cfg.DeptID, err)
		return
	}
	filter, err := cfg.notificationFilterRegexp()
	if err != nil {
		log.Printf("type=appointment event=skip deptId=%s reason=%q", cfg.DeptID, err)
		return
	}

	req, err := newDoctorInfoRequest(cfg)
	if err != nil {
		log.Printf("type=appointment event=error step=build_doctor_info deptId=%s err=%q", cfg.DeptID, err)
		return
	}

	resp, err := doctorInfoClient.Do(req)
	if err != nil {
		log.Printf("type=appointment event=error step=request_doctor_info deptId=%s err=%q", cfg.DeptID, err)
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		log.Printf("type=appointment event=error step=read_doctor_info deptId=%s status=%d err=%q", cfg.DeptID, resp.StatusCode, err)
		return
	}

	var result DoctorInfoResponse
	if err := json.Unmarshal(body, &result); err != nil {
		log.Printf("type=appointment event=error step=parse_doctor_info deptId=%s status=%d err=%q", cfg.DeptID, resp.StatusCode, err)
		return
	}

	if isSessionExpired(result) {
		handleSessionExpired(store, cfg, fmt.Sprintf("status=%d state=%q errMsg=%q", resp.StatusCode, result.State, result.ErrMsg))
		return
	}

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		log.Printf("type=appointment event=error step=doctor_info_http_status deptId=%s status=%d state=%q errMsg=%q", cfg.DeptID, resp.StatusCode, result.State, result.ErrMsg)
		return
	}

	if !strings.EqualFold(strings.TrimSpace(result.State), "ok") {
		log.Printf("type=appointment event=error step=doctor_info_api deptId=%s status=%d state=%q errMsg=%q", cfg.DeptID, resp.StatusCode, result.State, result.ErrMsg)
		return
	}

	appointments, candidateDoctors := collectAvailableAppointments(result, cfg.DeptID)
	stats := RequestStats{
		Doctors:          len(result.Obj),
		CandidateDoctors: candidateDoctors,
		AvailableSlots:   len(appointments),
	}

	for _, appointment := range appointments {
		if !matchesNotificationFilter(filter, appointment) {
			continue
		}
		sent, failed, cooldownSkipped := processAppointment(cfg, appointment)
		stats.NotifySent += sent
		stats.NotifyFailed += failed
		stats.CooldownSkipped += cooldownSkipped
	}

	log.Printf("type=appointment event=done deptId=%s doctors=%d candidateDoctors=%d availableSlots=%d notifySent=%d notifyFailed=%d cooldownSkipped=%d",
		cfg.DeptID, stats.Doctors, stats.CandidateDoctors, stats.AvailableSlots, stats.NotifySent, stats.NotifyFailed, stats.CooldownSkipped)
}

func newDoctorInfoRequest(cfg AppConfig) (*http.Request, error) {
	payload := DoctorInfoRequest{
		DeptID:    cfg.DeptID,
		QueryType: 1,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequest(http.MethodPost, DoctorInfoURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("mp-sessionid", cfg.MPSessionID)
	req.Header.Set("User-Agent", DoctorInfoUserAgent)
	req.Header.Set("Referer", DoctorInfoReferer)
	return req, nil
}

func isSessionExpired(result DoctorInfoResponse) bool {
	if !strings.EqualFold(strings.TrimSpace(result.State), "fail") {
		return false
	}
	return strings.Contains(result.ErrMsg, "登录信息已过期") ||
		strings.Contains(result.ErrMsg, "请重新登录")
}

func handleSessionExpired(store *ConfigStore, cfg AppConfig, reason string) {
	_ = RobotSpeak(cfg.FeishuWebhookURL, "mp-sessionid 过期啦！！")
	if err := store.ClearMPSession(); err != nil {
		log.Printf("type=appointment event=session_expired deptId=%s reason=%q clearSession=false err=%q", cfg.DeptID, reason, err)
		return
	}
	log.Printf("type=appointment event=session_expired deptId=%s reason=%q clearSession=true", cfg.DeptID, reason)
}

func collectAvailableAppointments(result DoctorInfoResponse, deptID string) ([]AvailableAppointment, int) {
	var appointments []AvailableAppointment
	candidateDoctorIDs := make(map[string]struct{})

	for _, doctor := range result.Obj {
		for _, regInfo := range doctor.RegInfos {
			if strings.TrimSpace(regInfo.DeptID) != strings.TrimSpace(deptID) {
				continue
			}
			for _, timeInfo := range regInfo.TimeInfos {
				for _, detail := range timeInfo.Details {
					left := int(detail.RegLeaveCount)
					if left <= 0 {
						continue
					}

					doctorID := firstNonEmpty(regInfo.DoctorID, doctor.DoctorID)
					candidateDoctorIDs[doctorID] = struct{}{}
					appointments = append(appointments, AvailableAppointment{
						DoctorID:        doctorID,
						DoctorName:      firstNonEmpty(regInfo.DoctorName, doctor.DoctorName, doctorID),
						DoctorTitle:     firstNonEmpty(regInfo.DoctorTitle, doctor.Title, detail.RegisterTypeName, "未知职称"),
						DeptID:          regInfo.DeptID,
						DeptName:        doctor.DeptName,
						RegDate:         timeInfo.RegDate,
						RegWeekDay:      timeInfo.RegWeekDay,
						TimeID:          detail.TimeID,
						TimeName:        detail.TimeName,
						RegisterType:    detail.RegisterTypeName,
						TreatFeeInCents: int(detail.TreatFee),
						RegLeaveCount:   left,
					})
				}
			}
		}
	}

	return appointments, len(candidateDoctorIDs)
}

func (c AppConfig) notificationFilterRegexp() (*regexp.Regexp, error) {
	pattern := strings.TrimSpace(c.NotificationFilterRegex)
	if pattern == "" {
		return nil, nil
	}
	return regexp.Compile(pattern)
}

func matchesNotificationFilter(re *regexp.Regexp, appointment AvailableAppointment) bool {
	if re == nil {
		return true
	}

	fee := float64(appointment.TreatFeeInCents) / 100
	text := strings.Join([]string{
		appointment.DoctorName,
		appointment.DoctorTitle,
		firstNonEmpty(appointment.DeptName, appointment.DeptID),
		appointment.RegDate,
		appointment.RegWeekDay,
		appointment.TimeName,
		firstNonEmpty(appointment.RegisterType, "未知"),
		fmt.Sprintf("%.2f", fee),
		strconv.Itoa(appointment.RegLeaveCount),
	}, "\n")
	return re.MatchString(text)
}

func processAppointment(cfg AppConfig, appointment AvailableAppointment) (int, int, int) {
	fee := float64(appointment.TreatFeeInCents) / 100
	cooldown := NotifyCooldown
	if fee > 150 {
		cooldown = HighFeeNotifyCooldown
	}

	slotKey := strings.Join([]string{
		appointment.DoctorID,
		appointment.DeptID,
		appointment.RegDate,
		firstNonEmpty(appointment.TimeID, appointment.TimeName),
	}, "|")

	now := time.Now()
	if lastNotifyAt, exists := lastNotifyAtBySlot[slotKey]; exists && now.Sub(lastNotifyAt) < cooldown {
		return 0, 0, 1
	}

	msg := fmt.Sprintf("通知时间：%s\n有号：%s（%s），科室：%s，出诊时间：%s %s %s，号别：%s，费用：%.2f，剩余号源：%d",
		now.Format("2006-01-02 15:04:05"),
		appointment.DoctorName,
		appointment.DoctorTitle,
		firstNonEmpty(appointment.DeptName, appointment.DeptID),
		appointment.RegDate,
		appointment.RegWeekDay,
		appointment.TimeName,
		firstNonEmpty(appointment.RegisterType, "未知"),
		fee,
		appointment.RegLeaveCount,
	)

	if err := RobotSpeak(cfg.FeishuWebhookURL, msg); err != nil {
		return 0, 1, 0
	}

	lastNotifyAtBySlot[slotKey] = now
	return 1, 0, 0
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
