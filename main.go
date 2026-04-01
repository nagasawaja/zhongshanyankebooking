package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const DefaultIntervalSeconds = 30 // 默认每 30 秒执行一次
const NotifyCooldown = 30 * time.Minute
const HighFeeNotifyCooldown = 12 * time.Hour
const ConfigFilePath = "config.json"
const AdminListenAddr = "127.0.0.1:8080"

var lastNotifyAtBySlot = map[string]time.Time{}

type AppConfig struct {
	JSessionID       string
	FeishuWebhookURL string
	FeishuSecret     string
	DeptID           string
	IntervalSeconds  int
	Remark           string
}

type AllListResponse struct {
	Msg           string   `json:"msg"`
	OutDoctorList []Doctor `json:"outDoctorList"`
	Code          string   `json:"code"`
}

type Doctor struct {
	DoctorName    string `json:"doctorName"`
	DoctorCode    string `json:"doctorCode"`
	DoctorTitle   string `json:"doctorTitle"`
	Title         string `json:"title"`
	RegLeaveCount int    `json:"regLeaveCount"`
}

type DoctorScheduleStruct struct {
	Code             interface{} `json:"code"`
	Msg              string      `json:"msg"`
	DoctorName       string      `json:"doctorName"`
	Title            string      `json:"title"`
	DoctorCode       string      `json:"doctorCode"`
	Desc             string      `json:"desc"`
	ImgURL           string      `json:"imgUrl"`
	PatientCount     int         `json:"patientCount"`
	RegDate          string      `json:"regDate"`
	DeptName         string      `json:"deptName"`
	RegList          []RegItem   `json:"regList"`
	NotAvailableList []string    `json:"notAvailableList"`
	SpecialDeptList  interface{} `json:"specialDeptList"`
}

type RegItem struct {
	Date            string           `json:"date"`
	InnerDoctorName string           `json:"innerDoctorName"`
	InnerDeptName   string           `json:"innerDeptName"`
	InnerTitle      string           `json:"innerTitle"`
	Available       interface{}      `json:"available"`
	InnerType       string           `json:"innerType"`
	InnerMajorID    string           `json:"innerMajorId"`
	Morning         *SessionSchedule `json:"morning,omitempty"`
	Afternoon       *SessionSchedule `json:"afternoon,omitempty"`
	InnerHospital   string           `json:"innerHospital,omitempty"`
}

type SessionSchedule struct {
	Date          string     `json:"date"`
	DeptName      string     `json:"deptName"`
	RegLeaveCount string     `json:"regLeaveCount"`
	IsTimeDiv     string     `json:"isTimeDiv"`
	Fee           string     `json:"fee"`
	Type          string     `json:"type"`
	TimeName      string     `json:"timeName"`
	RegTotalCount string     `json:"regTotalCount"`
	TreatFee      string     `json:"treatFee"`
	Time          string     `json:"time"`
	DeptCode      string     `json:"deptCode"`
	TimesoltList  []TimeSlot `json:"timesoltList"`
	InnerHospital string     `json:"innerHospital"`
	InnerMajorID  string     `json:"innerMajorId"`
}

type TimeSlot struct {
	RegTotalCount string `json:"regTotalCount"`
	RegLeaveCount string `json:"regLeaveCount"`
	StartTime     string `json:"startTime"`
	EndTime       string `json:"endTime"`
}

type RequestStats struct {
	Doctors          int
	CandidateDoctors int
	ScheduleErrors   int
	InvalidSchedules int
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

	deptID := cfg.DeptID
	url := "https://zocwbyypt.gzzoc.com/MedicalMobile/client/register/doctor/allList?deptCode=" + deptID + "&patientId="

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		log.Printf("type=appointment event=error step=build_all_list deptId=%s err=%q", deptID, err)
		return
	}

	// 按你的 curl 设置请求头
	req.Header.Set("Host", "zocwbyypt.gzzoc.com")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Cookie", "JSESSIONID="+cfg.JSessionID)
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 MicroMessenger/8.0.69(0x1800452d) NetType/WIFI Language/zh_CN")
	req.Header.Set("Referer", "https://zocwbyypt.gzzoc.com/MedicalMobile/dist/?")
	req.Header.Set("Sec-Fetch-Dest", "empty")
	req.Header.Set("Accept-Language", "zh-CN,zh-Hans;q=0.9")
	req.Header.Set("Accept-Encoding", "gzip") // 对应 --compressed

	client := &http.Client{
		Timeout: 20 * time.Second,
	}

	resp, err := client.Do(req)
	if err != nil {
		log.Printf("type=appointment event=error step=request_all_list deptId=%s err=%q", deptID, err)
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		log.Printf("type=appointment event=error step=read_all_list deptId=%s status=%d err=%q", deptID, resp.StatusCode, err)
		return
	}

	var result AllListResponse
	if err := json.Unmarshal(body, &result); err != nil {
		handleSessionExpired(store, cfg, deptID, fmt.Sprintf("unmarshal_failed status=%d", resp.StatusCode), "session过期啦！！")
		return
	}

	if result.Msg != "成功" {
		handleSessionExpired(store, cfg, deptID, fmt.Sprintf("invalid_response status=%d msg=%q code=%q", resp.StatusCode, result.Msg, result.Code), "session过期啦！！")
		return
	}

	stats := RequestStats{
		Doctors: len(result.OutDoctorList),
	}

	for _, doctor := range result.OutDoctorList {
		if doctor.DoctorCode == "" {
			continue
		}

		if doctor.RegLeaveCount <= 0 {
			continue
		}
		stats.CandidateDoctors++
		scheduleBody, scheduleStatus, scheduleErr := getDoctorSchedule(deptID, doctor.DoctorCode, cfg.JSessionID)
		time.Sleep(1 * time.Second)
		if scheduleErr != nil {
			stats.ScheduleErrors++
			continue
		}
		sent, failed, cooldownSkipped, invalidSchedule := processDoctorSchedule(cfg, doctor, scheduleBody)
		if scheduleStatus != http.StatusOK {
			stats.ScheduleErrors++
		}
		if invalidSchedule {
			stats.InvalidSchedules++
		}
		stats.NotifySent += sent
		stats.NotifyFailed += failed
		stats.CooldownSkipped += cooldownSkipped
	}

	log.Printf("type=appointment event=done deptId=%s doctors=%d candidateDoctors=%d scheduleErrors=%d invalidSchedules=%d notifySent=%d notifyFailed=%d cooldownSkipped=%d",
		deptID, stats.Doctors, stats.CandidateDoctors, stats.ScheduleErrors, stats.InvalidSchedules, stats.NotifySent, stats.NotifyFailed, stats.CooldownSkipped)
}

func handleSessionExpired(store *ConfigStore, cfg AppConfig, deptID, reason, message string) {
	_ = RobotSpeak(cfg.FeishuWebhookURL, cfg.FeishuSecret, message)
	if err := store.ClearSession(); err != nil {
		log.Printf("type=appointment event=session_expired deptId=%s reason=%q clearSession=false err=%q", deptID, reason, err)
		return
	}
	log.Printf("type=appointment event=session_expired deptId=%s reason=%q clearSession=true", deptID, reason)
}

func getDoctorSchedule(deptID, doctorCode, jsSessionID string) ([]byte, int, error) {
	baseURL := "https://zocwbyypt.gzzoc.com/MedicalMobile/client/register/doctor/schedule"

	query := url.Values{}
	query.Set("deptId", deptID)
	query.Set("doctorCode", doctorCode)
	query.Set("patientId", "")
	query.Set("sourceDeptId", deptID)

	req, err := http.NewRequest(http.MethodGet, baseURL+"?"+query.Encode(), nil)
	if err != nil {
		return nil, 0, err
	}

	req.Header.Set("Host", "zocwbyypt.gzzoc.com")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Cookie", "JSESSIONID="+jsSessionID)
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 MicroMessenger/8.0.69(0x1800452d) NetType/WIFI Language/zh_CN")
	req.Header.Set("Referer", "https://zocwbyypt.gzzoc.com/MedicalMobile/dist/?")
	req.Header.Set("Sec-Fetch-Dest", "empty")
	req.Header.Set("Accept-Language", "zh-CN,zh-Hans;q=0.9")
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

func processDoctorSchedule(cfg AppConfig, doctor Doctor, scheduleBody []byte) (int, int, int, bool) {
	var schedule DoctorScheduleStruct
	if err := json.Unmarshal(scheduleBody, &schedule); err != nil {
		return 0, 0, 0, true
	}

	if !isCodeZero(schedule.Code) {
		return 0, 0, 0, true
	}

	var sent, failed, cooldownSkipped int
	for _, reg := range schedule.RegList {
		if !isAvailableTrue(reg.Available) {
			continue
		}
		s1, f1, c1 := processSession(cfg, schedule, reg, reg.Morning)
		s2, f2, c2 := processSession(cfg, schedule, reg, reg.Afternoon)
		sent += s1 + s2
		failed += f1 + f2
		cooldownSkipped += c1 + c2
	}
	return sent, failed, cooldownSkipped, false
}

func processSession(cfg AppConfig, schedule DoctorScheduleStruct, reg RegItem, session *SessionSchedule) (int, int, int) {
	if session == nil {
		return 0, 0, 0
	}

	fee, ok := parseFloat(session.TreatFee)
	if !ok {
		return 0, 0, 0
	}

	cooldown := NotifyCooldown
	if fee > 150 {
		cooldown = HighFeeNotifyCooldown
	}

	var sent, failed, cooldownSkipped int
	for _, slot := range session.TimesoltList {
		left, ok := parseInt(slot.RegLeaveCount)
		if !ok || left == 0 {
			continue
		}

		doctorName := firstNonEmpty(schedule.DoctorName, reg.InnerDoctorName, schedule.DoctorCode)
		title := firstNonEmpty(reg.InnerTitle, schedule.Title, "未知职称")
		when := firstNonEmpty(reg.Date, session.Date)
		if when == "" {
			when = time.Now().Format("2006-01-02")
		}

		slotKey := strings.Join([]string{
			schedule.DoctorCode,
			when,
			firstNonEmpty(session.TimeName, session.Time),
			slot.StartTime,
			slot.EndTime,
		}, "|")

		now := time.Now()
		if lastNotifyAt, exists := lastNotifyAtBySlot[slotKey]; exists && now.Sub(lastNotifyAt) < cooldown {
			cooldownSkipped++
			continue
		}

		msg := fmt.Sprintf("通知时间：%s\n有号：%s（%s），出诊时间：%s %s-%s，费用：%.2f，剩余号源：%d",
			now.Format("2006-01-02 15:04:05"), doctorName, title, when, slot.StartTime, slot.EndTime, fee, left)

		if err := RobotSpeak(cfg.FeishuWebhookURL, cfg.FeishuSecret, msg); err != nil {
			failed++
			continue
		}

		lastNotifyAtBySlot[slotKey] = now
		sent++
	}
	return sent, failed, cooldownSkipped
}

func isCodeZero(v interface{}) bool {
	switch value := v.(type) {
	case float64:
		return value == 0
	case string:
		return strings.TrimSpace(value) == "0"
	default:
		return false
	}
}

func isAvailableTrue(v interface{}) bool {
	switch value := v.(type) {
	case bool:
		return value
	case string:
		trimmed := strings.ToLower(strings.TrimSpace(value))
		return trimmed == "true" || trimmed == "1"
	case float64:
		return value != 0
	default:
		return false
	}
}

func parseFloat(s string) (float64, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0, false
	}
	return f, true
}

func parseInt(s string) (int, bool) {
	i, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, false
	}
	return i, true
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
