package main

import (
	"encoding/json"
	"errors"
	"html/template"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type ConfigStore struct {
	mu   sync.RWMutex
	path string
	cfg  AppConfig
}

type AdminPageData struct {
	Config  AppConfig
	Message string
	Error   string
}

type APIResponse struct {
	OK      bool      `json:"ok"`
	Message string    `json:"message,omitempty"`
	Error   string    `json:"error,omitempty"`
	Config  AppConfig `json:"config"`
	Logs    []string  `json:"logs,omitempty"`
}

func (c AppConfig) Normalize() AppConfig {
	interval := c.IntervalSeconds
	if interval <= 0 {
		interval = DefaultIntervalSeconds
	}
	deptID := strings.TrimSpace(c.DeptID)
	if deptID == "" {
		deptID = "650"
	}

	return AppConfig{
		MPSessionID:             strings.TrimSpace(c.MPSessionID),
		FeishuWebhookURL:        strings.TrimSpace(c.FeishuWebhookURL),
		DeptID:                  deptID,
		IntervalSeconds:         interval,
		NotificationFilterRegex: strings.TrimSpace(c.NotificationFilterRegex),
		Remark:                  strings.TrimSpace(c.Remark),
	}
}

func (c AppConfig) Validate() error {
	var missing []string
	if strings.TrimSpace(c.MPSessionID) == "" {
		missing = append(missing, "MPSessionID")
	}
	if strings.TrimSpace(c.FeishuWebhookURL) == "" {
		missing = append(missing, "FeishuWebhookURL")
	}
	if strings.TrimSpace(c.DeptID) == "" {
		missing = append(missing, "DeptID")
	}
	if len(missing) > 0 {
		return errors.New("missing required config: " + strings.Join(missing, ", "))
	}
	if c.IntervalSeconds <= 0 {
		return errors.New("IntervalSeconds must be greater than 0")
	}
	return nil
}

func (c AppConfig) IntervalDuration() time.Duration {
	return time.Duration(c.Normalize().IntervalSeconds) * time.Second
}

func NewConfigStore(path string) (*ConfigStore, error) {
	store := &ConfigStore{path: path}
	cfg, err := loadConfigFile(path)
	if err != nil {
		log.Printf("fn=NewConfigStore file=%s event=load_failed err=%v", path, err)
		return nil, err
	}
	store.cfg = cfg.Normalize()
	return store, nil
}

func loadConfigFile(path string) (AppConfig, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg := AppConfig{}
			if err := saveConfigFile(path, cfg); err != nil {
				return AppConfig{}, err
			}
			return cfg, nil
		}
		return AppConfig{}, err
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return AppConfig{}, nil
	}

	var cfg AppConfig
	if err := json.Unmarshal(body, &cfg); err != nil {
		return AppConfig{}, err
	}
	return cfg.Normalize(), nil
}

func saveConfigFile(path string, cfg AppConfig) error {
	body, err := json.MarshalIndent(cfg.Normalize(), "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')

	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, body, 0600); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func (s *ConfigStore) Get() AppConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

func (s *ConfigStore) Save(cfg AppConfig) error {
	cfg = cfg.Normalize()
	if err := saveConfigFile(s.path, cfg); err != nil {
		log.Printf("fn=ConfigStore.Save file=%s event=write_failed err=%v", s.path, err)
		return err
	}

	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()
	return nil
}

func (s *ConfigStore) ClearMPSession() error {
	s.mu.Lock()
	cfg := s.cfg
	cfg.MPSessionID = ""
	cfg = cfg.Normalize()
	if err := saveConfigFile(s.path, cfg); err != nil {
		s.mu.Unlock()
		log.Printf("fn=ConfigStore.ClearMPSession file=%s event=write_failed err=%v", s.path, err)
		return err
	}
	s.cfg = cfg
	s.mu.Unlock()
	return nil
}

func StartAdminServer(addr string, store *ConfigStore) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		renderAdminPage(w, AdminPageData{
			Config: store.Get(),
		})
	})
	mux.HandleFunc("/api/config/load", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		cfg := store.Get()
		log.Printf("fn=StartAdminServer route=/api/config/load event=load_ok deptId=%s intervalSeconds=%d hasSession=%t", cfg.DeptID, cfg.IntervalSeconds, strings.TrimSpace(cfg.MPSessionID) != "")
		writeJSON(w, http.StatusOK, APIResponse{
			OK:      true,
			Message: "读取成功",
			Config:  cfg,
		})
	})
	mux.HandleFunc("/api/logs/load", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, APIResponse{
			OK:      true,
			Message: "读取成功",
			Logs:    recentLogs.List(),
		})
	})
	mux.HandleFunc("/api/config/save", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		defer r.Body.Close()

		var cfg AppConfig
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			log.Printf("fn=StartAdminServer route=/api/config/save event=decode_json_failed err=%v", err)
			writeJSON(w, http.StatusBadRequest, APIResponse{
				OK:    false,
				Error: "JSON 解析失败: " + err.Error(),
			})
			return
		}
		cfg = cfg.Normalize()
		log.Printf("fn=StartAdminServer route=/api/config/save event=save_request deptId=%s intervalSeconds=%d hasSession=%t", cfg.DeptID, cfg.IntervalSeconds, strings.TrimSpace(cfg.MPSessionID) != "")
		if _, err := cfg.notificationFilterRegexp(); err != nil {
			writeJSON(w, http.StatusBadRequest, APIResponse{
				OK:     false,
				Error:  "通知过滤正则无效: " + err.Error(),
				Config: cfg,
			})
			return
		}

		if err := store.Save(cfg); err != nil {
			writeJSON(w, http.StatusInternalServerError, APIResponse{
				OK:     false,
				Error:  "保存失败：" + err.Error(),
				Config: cfg,
			})
			return
		}

		msg := "保存成功，下一轮轮询会自动使用最新配置。"
		if err := cfg.Validate(); err != nil {
			msg += " 当前配置仍不完整：" + err.Error()
		}
		log.Printf("fn=StartAdminServer route=/api/config/save event=save_ok deptId=%s intervalSeconds=%d hasSession=%t", cfg.DeptID, cfg.IntervalSeconds, strings.TrimSpace(cfg.MPSessionID) != "")
		writeJSON(w, http.StatusOK, APIResponse{
			OK:      true,
			Message: msg,
			Config:  cfg,
		})
	})

	return http.ListenAndServe(addr, mux)
}

func writeJSON(w http.ResponseWriter, status int, payload APIResponse) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func renderAdminPage(w http.ResponseWriter, data AdminPageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := adminPageTemplate.Execute(w, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

var adminPageTemplate = template.Must(template.New("admin").Parse(`<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>zhongshanyankebooking 配置管理</title>
  <style>
    :root {
      color-scheme: light;
      --bg: #f7f4ee;
      --panel: #fffdf8;
      --line: #d7cdbf;
      --text: #2d241d;
      --muted: #786756;
      --accent: #b55e3c;
      --accent-dark: #8f4529;
      --ok-bg: #e9f6e9;
      --ok-text: #205c2d;
      --err-bg: #fdeceb;
      --err-text: #8c2c22;
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      font-family: "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", sans-serif;
      background:
        radial-gradient(circle at top right, rgba(181,94,60,0.14), transparent 28%),
        linear-gradient(180deg, #fbf7f1 0%, var(--bg) 100%);
      color: var(--text);
    }
    .wrap {
      max-width: 1280px;
      margin: 40px auto;
      padding: 0 20px;
    }
    .grid {
      display: grid;
      grid-template-columns: minmax(0, 1.1fr) minmax(320px, 0.9fr);
      gap: 20px;
      align-items: start;
    }
    .panel {
      background: var(--panel);
      border: 1px solid var(--line);
      border-radius: 20px;
      padding: 28px;
      box-shadow: 0 18px 45px rgba(63, 42, 23, 0.08);
    }
    h1 {
      margin: 0 0 10px;
      font-size: 30px;
    }
    p {
      margin: 0 0 16px;
      color: var(--muted);
      line-height: 1.6;
    }
    .hint {
      margin-top: 8px;
      font-size: 14px;
    }
    .banner {
      border-radius: 12px;
      padding: 12px 14px;
      margin: 16px 0;
      font-size: 14px;
    }
    .banner.ok {
      background: var(--ok-bg);
      color: var(--ok-text);
    }
    .banner.err {
      background: var(--err-bg);
      color: var(--err-text);
    }
    form {
      margin-top: 18px;
    }
    label {
      display: block;
      margin-top: 18px;
      margin-bottom: 8px;
      font-weight: 600;
    }
    input, textarea {
      width: 100%;
      padding: 12px 14px;
      border: 1px solid var(--line);
      border-radius: 12px;
      font: inherit;
      background: #fff;
      color: var(--text);
    }
    input:focus, textarea:focus {
      outline: none;
      border-color: var(--accent);
      box-shadow: 0 0 0 4px rgba(181,94,60,0.12);
    }
    fieldset {
      margin: 18px 0 0;
      padding: 0;
      border: 0;
    }
    legend {
      margin-bottom: 8px;
      font-weight: 600;
    }
    .radio-options {
      display: grid;
      gap: 8px;
    }
    .radio-option {
      display: flex;
      align-items: center;
      gap: 10px;
      margin: 0;
      padding: 11px 14px;
      border: 1px solid var(--line);
      border-radius: 12px;
      background: #fff;
      cursor: pointer;
    }
    .radio-option:has(input:checked) {
      border-color: var(--accent);
      background: rgba(181,94,60,0.08);
    }
    .radio-option input {
      width: auto;
      margin: 0;
      accent-color: var(--accent);
    }
    textarea {
      min-height: 110px;
      resize: vertical;
    }
    button {
      margin-top: 22px;
      border: 0;
      border-radius: 999px;
      background: var(--accent);
      color: #fff;
      padding: 12px 20px;
      font: inherit;
      font-weight: 700;
      cursor: pointer;
    }
    button:hover {
      background: var(--accent-dark);
    }
    .foot {
      margin-top: 20px;
      font-size: 13px;
      color: var(--muted);
    }
    .logs {
      min-height: 620px;
      max-height: 75vh;
      overflow: auto;
      border-radius: 16px;
      border: 1px solid var(--line);
      background: #fffaf2;
      padding: 14px;
      font-family: Menlo, Monaco, Consolas, monospace;
      font-size: 13px;
      line-height: 1.6;
      white-space: pre-wrap;
      word-break: break-word;
    }
    .log-line {
      padding: 6px 0;
      border-bottom: 1px dashed rgba(120,103,86,0.18);
    }
    .log-line:last-child {
      border-bottom: 0;
    }
    .panel-head {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 16px;
      margin-bottom: 12px;
    }
    .mini-btn {
      margin-top: 0;
      padding: 8px 14px;
      font-size: 13px;
    }
    code {
      background: rgba(45,36,29,0.06);
      padding: 2px 6px;
      border-radius: 6px;
    }
    @media (max-width: 980px) {
      .grid {
        grid-template-columns: 1fr;
      }
      .logs {
        max-height: 50vh;
      }
    }
  </style>
</head>
<body>
  <div class="wrap">
    <div class="grid">
      <div class="panel">
        <h1>配置管理</h1>
        <p>这个页面会直接读写本地 <code>config.json</code>。保存后，程序下一轮轮询会自动使用最新的 session 和飞书配置。</p>
        <p class="hint">建议只在本机访问，默认监听地址是 <code>127.0.0.1:8080</code>。</p>
        <div id="message" class="banner ok" hidden></div>
        <div id="error" class="banner err" hidden></div>
        <form id="config-form">
          <label for="mp_session_id">mp-sessionid</label>
          <textarea id="mp_session_id" name="mp_session_id" spellcheck="false">{{.Config.MPSessionID}}</textarea>

          <label for="feishu_webhook_url">飞书 Webhook URL</label>
          <textarea id="feishu_webhook_url" name="feishu_webhook_url" spellcheck="false">{{.Config.FeishuWebhookURL}}</textarea>

          <fieldset>
            <legend>科室</legend>
            <div class="radio-options">
              <label class="radio-option">
                <input name="dept_id" type="radio" value="650" required{{if eq .Config.DeptID "650"}} checked{{end}}>
                <span>区庄-斜视弱视（650）</span>
              </label>
              <label class="radio-option">
                <input name="dept_id" type="radio" value="1167"{{if eq .Config.DeptID "1167"}} checked{{end}}>
                <span>珠江新城-小儿综合（1167）</span>
              </label>
              <label class="radio-option">
                <input name="dept_id" type="radio" value="10134"{{if eq .Config.DeptID "10134"}} checked{{end}}>
                <span>区庄-小儿综合（10134）</span>
              </label>
              <label class="radio-option">
                <input name="dept_id" type="radio" value="637"{{if eq .Config.DeptID "637"}} checked{{end}}>
                <span>区庄-综合门诊（637）</span>
              </label>
              <label class="radio-option">
                <input name="dept_id" type="radio" value="653"{{if eq .Config.DeptID "653"}} checked{{end}}>
                <span>区庄-中医眼病（653）</span>
              </label>
            </div>
          </fieldset>

          <label for="interval_seconds">轮询间隔（秒）</label>
          <input id="interval_seconds" name="interval_seconds" type="number" min="1" step="1" value="{{.Config.IntervalSeconds}}">

          <label for="notification_filter_regex">通知过滤正则（可空）</label>
          <textarea id="notification_filter_regex" name="notification_filter_regex" spellcheck="false" placeholder="例如：张三|上午">{{.Config.NotificationFilterRegex}}</textarea>
          <p class="hint">留空不过滤；填写后，仅匹配医生、职称、科室、日期、时段、号别、费用或余号的有号记录会通知。</p>

          <label for="remark">Remark</label>
          <textarea id="remark" name="remark" spellcheck="false">{{.Config.Remark}}</textarea>

          <button type="submit">保存配置</button>
        </form>
        <div class="foot">如果配置不完整，轮询任务会跳过，但管理页面仍然可以正常打开。修改轮询间隔后，下一轮等待周期会自动使用新值。</div>
      </div>

      <div class="panel">
        <div class="panel-head">
          <div>
            <h1>最近日志</h1>
            <p>展示最近 100 条日志，页面会自动刷新。</p>
          </div>
          <button id="refresh-logs" class="mini-btn" type="button">刷新日志</button>
        </div>
        <div id="logs" class="logs"></div>
      </div>
    </div>
  </div>
  <script>
    const form = document.getElementById('config-form');
    const messageEl = document.getElementById('message');
    const errorEl = document.getElementById('error');
    const logsEl = document.getElementById('logs');
    const refreshLogsBtn = document.getElementById('refresh-logs');

    function setBanner(el, text) {
      el.textContent = text || '';
      el.hidden = !text;
    }

    function fillForm(config) {
      document.getElementById('mp_session_id').value = config.MPSessionID || '';
      document.getElementById('feishu_webhook_url').value = config.FeishuWebhookURL || '';
      document.querySelectorAll('input[name="dept_id"]').forEach((option) => {
        option.checked = option.value === config.DeptID;
      });
      document.getElementById('interval_seconds').value = config.IntervalSeconds || 30;
      document.getElementById('notification_filter_regex').value = config.NotificationFilterRegex || '';
      document.getElementById('remark').value = config.Remark || '';
    }

    function renderLogs(logs) {
      if (!logs || logs.length === 0) {
        logsEl.textContent = '暂无日志';
        return;
      }
      logsEl.innerHTML = logs.map((line) => '<div class="log-line">' + escapeHtml(line) + '</div>').join('');
      logsEl.scrollTop = logsEl.scrollHeight;
    }

    function escapeHtml(value) {
      return String(value)
        .replaceAll('&', '&amp;')
        .replaceAll('<', '&lt;')
        .replaceAll('>', '&gt;')
        .replaceAll('"', '&quot;')
        .replaceAll("'", '&#39;');
    }

    async function loadConfig() {
      const resp = await fetch('/api/config/load', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({})
      });
      const data = await resp.json();
      if (!resp.ok || !data.ok) {
        throw new Error(data.error || '读取配置失败');
      }
      fillForm(data.config || {});
      setBanner(messageEl, data.message || '');
      setBanner(errorEl, '');
    }

    async function loadLogs() {
      const resp = await fetch('/api/logs/load', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({})
      });
      const data = await resp.json();
      if (!resp.ok || !data.ok) {
        throw new Error(data.error || '读取日志失败');
      }
      renderLogs(data.logs || []);
    }

    form.addEventListener('submit', async (event) => {
      event.preventDefault();
      setBanner(messageEl, '');
      setBanner(errorEl, '');

      const payload = {
        MPSessionID: document.getElementById('mp_session_id').value,
        FeishuWebhookURL: document.getElementById('feishu_webhook_url').value,
        DeptID: document.querySelector('input[name="dept_id"]:checked')?.value || '',
        IntervalSeconds: Number(document.getElementById('interval_seconds').value),
        NotificationFilterRegex: document.getElementById('notification_filter_regex').value,
        Remark: document.getElementById('remark').value
      };

      try {
        const resp = await fetch('/api/config/save', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(payload)
        });
        const data = await resp.json();
        if (!resp.ok || !data.ok) {
          throw new Error(data.error || '保存失败');
        }
        fillForm(data.config || payload);
        setBanner(messageEl, data.message || '保存成功');
      } catch (err) {
        setBanner(errorEl, err.message || '保存失败');
      }
    });

    loadConfig().catch((err) => {
      setBanner(errorEl, err.message || '读取配置失败');
    });
    loadLogs().catch((err) => {
      logsEl.textContent = err.message || '读取日志失败';
    });
    refreshLogsBtn.addEventListener('click', () => {
      loadLogs().catch((err) => {
        logsEl.textContent = err.message || '读取日志失败';
      });
    });
    setInterval(() => {
      loadLogs().catch(() => {});
    }, 5000);
  </script>
</body>
</html>`))
