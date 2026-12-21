package wechat

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Strugglingtt/MediaPlatforms-Kit/scraper"
	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
)

const GREETING_URL = "https://channels.weixin.qq.com/platform/private_msg"

const defaultReplyCooldown = 5 * time.Second

//go:embed greeting.js
var greetingScript string

type GreetingOptions struct {
	BaseDir   string
	ReplyText string
	// ReplyCooldown 控制相邻两次打招呼回复的最短间隔。
	ReplyCooldown time.Duration
	Headless      bool
	FollowUpOnly  bool
	OnReply       func(name, result string, sent bool)
	OnFollowUp    func(name, lastText, lastPath string)
}

type GreetingLoginStatus struct {
	LoggedIn bool
	Stage    string
	QRCode   string
	Busy     bool
	Error    string
}

// GreetingClient 的浏览器由账号任务串行管理，状态和开关可以并发访问。
type GreetingClient struct {
	options       GreetingOptions
	mu            sync.RWMutex
	settingsMu    sync.RWMutex
	status        GreetingLoginStatus
	enabled       bool
	replyText     string
	page          *rod.Page
	closeBrowser  func()
	profileDir    string
	replyCooldown time.Duration
}

func NewGreetingClient(options GreetingOptions) (*GreetingClient, error) {
	if strings.TrimSpace(options.BaseDir) == "" {
		return nil, errors.New("视频号自动回复缺少账号目录")
	}
	replyCooldown := options.ReplyCooldown
	if replyCooldown <= 0 {
		replyCooldown = defaultReplyCooldown
	}
	return &GreetingClient{options: options, replyText: options.ReplyText, replyCooldown: replyCooldown, status: GreetingLoginStatus{Stage: "idle"}}, nil
}

func (c *GreetingClient) Status() GreetingLoginStatus {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.status
}

func (c *GreetingClient) setStatus(status GreetingLoginStatus) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status = status
}

func (c *GreetingClient) SetAutoReply(enabled bool) {
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	c.enabled = enabled
}

func (c *GreetingClient) SetReplyText(replyText string) {
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	c.replyText = replyText
}

func (c *GreetingClient) Close() {
	if c.closeBrowser != nil {
		c.closeBrowser()
		c.page, c.closeBrowser = nil, nil
	}
	c.setStatus(GreetingLoginStatus{Stage: "idle"})
}

// HomeAccount 在同一浏览器中打开首页读取本人身份，私信页保持在当前会话。
func (c *GreetingClient) HomeAccount(ctx context.Context) (*Account, error) {
	if c.page == nil {
		return nil, errors.New("请先登录视频号助手")
	}
	page, err := c.page.Browser().Context(ctx).Page(proto.TargetCreateTarget{})
	if err != nil {
		return nil, err
	}
	defer page.Context(context.Background()).Timeout(3 * time.Second).Close()
	return wechatHomeAccount(page.Context(ctx))
}

// ImportSession atomically saves the latest creator-center session for the next browser start.
// 为新凭证使用独立配置目录，避免 Chrome 占用旧目录时阻塞会话恢复。
func (c *GreetingClient) ImportSession(ctx context.Context, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(data) == 0 {
		return errors.New("视频号登录凭证为空")
	}
	if err := os.MkdirAll(c.options.BaseDir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.options.BaseDir, "cookies-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err = tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	state, err := scraper.LoadState(tmpPath)
	if err != nil {
		return err
	}
	if len(state.ToRodCookies()) == 0 && len(state.Origins) == 0 {
		return errors.New("视频号登录凭证中没有可用的 cookie 或本地存储")
	}
	if err = os.Rename(tmpPath, filepath.Join(c.options.BaseDir, "cookies.json")); err != nil {
		return err
	}
	c.Close()
	logInfo("[wechat] 已导入视频号登录凭证")
	digest := sha256.Sum256(data)
	c.profileDir = filepath.Join(c.options.BaseDir, fmt.Sprintf("profile-%x", digest[:8]))
	return nil
}

// VerifySession starts a fresh browser from the imported session and waits for the inbox.
func (c *GreetingClient) VerifySession(ctx context.Context) error {
	return c.EnsureLogin(ctx)
}

func (c *GreetingClient) EnsureLogin(ctx context.Context) (err error) {
	startedAt := time.Now()
	logInfo("[wechat] 自动回复登录检查开始")
	defer func() {
		if err != nil {
			c.Close()
			logErr("[wechat] 自动回复登录检查失败:", err)
			c.setStatus(GreetingLoginStatus{Stage: "error", Error: err.Error()})
		}
	}()
	if c.page != nil {
		page := c.page.Context(ctx)
		ready, probeErr := scraper.SafeEval(page, 3*time.Second, greetingScript, "probe", 0, "")
		if probeErr == nil && ready.Value.Get("state").Str() == "ready" {
			logInfo("[wechat] 自动回复登录会话仍有效")
			c.setStatus(GreetingLoginStatus{Stage: "done", LoggedIn: true})
			logInfo("[wechat] 自动回复登录成功，耗时:", time.Since(startedAt).Round(time.Millisecond))
			return nil
		}
		c.Close()
	}
	logInfo("[wechat] 正在启动自动回复浏览器")
	c.setStatus(GreetingLoginStatus{Stage: "booting", Busy: true})
	profileDir := c.profileDir
	if profileDir == "" {
		profileDir = filepath.Join(c.options.BaseDir, "profile")
	}
	profileDir, err = filepath.Abs(profileDir)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(profileDir, 0700); err != nil {
		return err
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: c.options.Headless, UserDataDir: profileDir})
	if err != nil {
		return err
	}
	c.closeBrowser = scraper.CloseBrowserOnCancel(browser, nil)
	cookiePath := filepath.Join(c.options.BaseDir, "cookies.json")
	state, err := scraper.LoadState(cookiePath)
	if err != nil {
		return err
	}
	if cookies := state.ToRodCookies(); len(cookies) > 0 {
		if err = browser.Context(ctx).SetCookies(cookies); err != nil {
			return err
		}
	}
	scraper.ApplyStorage(browser, state)
	logInfo("[wechat] 自动回复浏览器启动完成，正在打开私信页面")
	c.page, err = browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		return err
	}
	page := c.page.Context(ctx)
	if err = page.Navigate(GREETING_URL); err != nil {
		return err
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		probe, err := scraper.SafeEval(page, 3*time.Second, greetingScript, "probe", 0, "")
		if err == nil && probe.Value.Get("state").Str() == "ready" {
			// 登录完成后原子替换凭证，供服务重启后恢复会话。
			tmp, err := os.CreateTemp(c.options.BaseDir, "cookies-*.tmp")
			if err != nil {
				return err
			}
			defer os.Remove(tmp.Name())
			if err = tmp.Close(); err != nil {
				return err
			}
			if err = scraper.SaveState(browser.Context(ctx), tmp.Name()); err != nil {
				return err
			}
			if err = os.Rename(tmp.Name(), cookiePath); err != nil {
				return err
			}
			c.setStatus(GreetingLoginStatus{Stage: "done", LoggedIn: true})
			return nil
		}
		if isWechatLoginPage(page) {
			for _, frame := range listFrames(page) {
				has, qr, err := frame.Has("img.web_qrcode_img, img.js_qrcode_img")
				if err != nil || !has {
					continue
				}
				image, err := scraper.SafeElementScreenshot(qr.Timeout(2*time.Second), proto.PageCaptureScreenshotFormatPng, 0)
				if err == nil {
					c.setStatus(GreetingLoginStatus{Stage: "waiting_scan", QRCode: scraper.QRDataURL(image), Busy: true})
					logInfo("[wechat] 自动回复等待扫码登录")
					break
				}
			}
		} else if rawURL := currentURL(page); wechatPlatformLoggedIn(rawURL) && strings.Split(rawURL, "?")[0] != GREETING_URL {
			if err := page.Navigate(GREETING_URL); err != nil {
				return err
			}
		}
	}
}

type greetingAction struct {
	State             string
	Name              string
	Key               string
	LastText          string
	IncomingSignature string
}

type greetingSession struct {
	Token          uint
	Name           string
	Key            string
	Mode           string
	Action         string
	Text           string
	Deadline       time.Time
	CaptureReadyAt time.Time
}

// Run alternates between greeting messages and private conversations.
func (c *GreetingClient) Run(ctx context.Context) (err error) {
	startedAt := time.Now()
	logInfo("[wechat] 自动回复任务启动")
	defer func() {
		if err != nil && ctx.Err() == nil {
			logErr("[wechat] 自动回复任务失败:", err)
			c.setStatus(GreetingLoginStatus{Stage: "error", Error: err.Error()})
		}
	}()
	if c.page == nil {
		return errors.New("请先登录视频号助手")
	}
	page := c.page.Context(ctx)
	initialMode := "greeting"
	if c.options.FollowUpOnly {
		initialMode = "private"
	}
	session := greetingSession{Action: "select", Mode: initialMode}
	greeted := make(map[string]bool)
	privateMessageBaselines := make(map[string]string)
	privateScanCursor := 0
	var inboxMissingSince time.Time
	var nextReplyAt time.Time
	lastRefresh := time.Now()
	// 视频号页面没有稳定的实时推送，短间隔轮询并轮流检查私信会话。
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		if time.Since(lastRefresh) >= 2*time.Minute {
			if err := page.Reload(); err != nil {
				return err
			}
			logInfo("[wechat] 自动回复页面已刷新")
			lastRefresh = time.Now()
			session = greetingSession{Action: "select", Mode: initialMode}
		}
		c.settingsMu.RLock()
		if !c.enabled {
			c.settingsMu.RUnlock()
			logInfo("[wechat] 自动回复任务停止，运行时长:", time.Since(startedAt).Round(time.Millisecond))
			return nil
		}
		if session.Action == "select" {
			session.Token++
		}
		if session.Action == "capture" && time.Now().Before(session.CaptureReadyAt) {
			c.settingsMu.RUnlock()
			continue
		}
		if session.Action == "select" && session.Mode == "greeting" && time.Now().Before(nextReplyAt) {
			c.settingsMu.RUnlock()
			continue
		}
		if session.Action != "confirm" && session.Action != "capture" {
			session.Text = strings.TrimSpace(c.replyText)
		}
		if session.Mode == "greeting" && session.Text == "" {
			c.settingsMu.RUnlock()
			return errors.New("自动回复文案为空")
		}
		knownKeys := make([]string, 0, len(greeted))
		for key := range greeted {
			knownKeys = append(knownKeys, key)
		}
		knownKeysJSON, marshalErr := json.Marshal(knownKeys)
		if marshalErr != nil {
			c.settingsMu.RUnlock()
			return marshalErr
		}
		action := session.Mode + "_" + session.Action
		response, evalErr := scraper.SafeEval(page, 3*time.Second, greetingScript, action, session.Token, session.Text, string(knownKeysJSON), privateScanCursor)
		c.settingsMu.RUnlock()
		if evalErr != nil {
			return evalErr
		}
		var result greetingAction
		if err := response.Value.Unmarshal(&result); err != nil {
			return err
		}
		if result.State != "missing" {
			inboxMissingSince = time.Time{}
		}
		switch result.State {
		case "missing":
			if inboxMissingSince.IsZero() {
				inboxMissingSince = time.Now()
			}
			if time.Since(inboxMissingSince) < 12*time.Second {
				continue
			}
			return errors.New("视频号助手私信页面已失效")
		case "selected":
			if session.Mode == "private" {
				privateScanCursor++
			}
			session.Name, session.Key = result.Name, result.Key
			session.Action = "submit"
			if session.Mode == "private" {
				session.Action = "capture"
				session.CaptureReadyAt = time.Now().Add(1200 * time.Millisecond)
			}
			session.Deadline = time.Now().Add(15 * time.Second)
		case "submitted":
			session.Action = "confirm"
			session.Deadline = time.Now().Add(30 * time.Second)
		case "observed":
			if session.Mode != "private" {
				session = greetingSession{Action: "select", Mode: initialMode}
				continue
			}
			baseline, exists := privateMessageBaselines[session.Key]
			if !exists {
				privateMessageBaselines[session.Key] = result.IncomingSignature
				logInfo("[wechat] 已建立私信消息基线，等待新消息:", result.Name)
				session = greetingSession{Action: "select", Mode: initialMode}
				continue
			}
			if baseline == result.IncomingSignature {
				session = greetingSession{Action: "select", Mode: initialMode}
				continue
			}
			logInfo("[wechat] 检测到私信新消息，准备截图推送:", result.Name)
			if session.Mode != "private" {
				session = greetingSession{Action: "select", Mode: initialMode}
				continue
			}
			image, screenshotErr := page.Screenshot(false, &proto.PageCaptureScreenshot{Format: proto.PageCaptureScreenshotFormatPng})
			screenshotPath := ""
			if screenshotErr == nil {
				directory := filepath.Join(c.options.BaseDir, "follow_up_screenshots")
				screenshotErr = os.MkdirAll(directory, 0700)
				if screenshotErr == nil {
					filename := fmt.Sprintf("%s.png", time.Now().Format("20060102-150405.000000000"))
					screenshotPath = filepath.Join(directory, filename)
					screenshotErr = os.WriteFile(screenshotPath, image, 0600)
				}
			}
			if screenshotErr == nil {
				privateMessageBaselines[session.Key] = result.IncomingSignature
				greeted[session.Key] = true
				logInfo("[wechat] 二次消息截图已保存:", screenshotPath)
				if c.options.OnFollowUp != nil {
					logInfo("[wechat] 正在推送二次消息截图")
					c.options.OnFollowUp(result.Name, result.LastText, screenshotPath)
				} else {
					logInfo("[wechat] 二次消息截图回调未配置，跳过推送")
				}
			} else {
				logErr("[wechat] 保存二次消息截图失败:", screenshotErr)
				c.report(session.Name, "私信截图保存失败: "+screenshotErr.Error(), false)
			}
			session = greetingSession{Action: "select", Mode: initialMode}
		case "idle":
			session.Action = "select"
			if c.options.FollowUpOnly || session.Mode == "greeting" {
				session.Mode = "private"
			} else {
				session.Mode = "greeting"
			}
		case "inactive", "waiting":
			if session.Action == "select" || time.Now().Before(session.Deadline) {
				continue
			}
			c.report(session.Name, "等待会话或发送结果超时", false)
			session = greetingSession{Action: "select", Mode: "private"}
		case "changed", "replied", "draft":
			session = greetingSession{Action: "select", Mode: "private"}
		case "failed", "sent":
			sent := result.State == "sent"
			message := "平台提示发送失败"
			if sent {
				message = "已回复打招呼消息"
				greeted[session.Key] = true
				if result.IncomingSignature != "" {
					privateMessageBaselines[session.Key] = result.IncomingSignature
				}
				nextReplyAt = time.Now().Add(c.replyCooldown)
			}
			logInfo("[wechat] 自动回复处理结果:", message)
			c.report(session.Name, message, sent)
			session = greetingSession{Action: "select", Mode: "private"}
		default:
			return fmt.Errorf("无法识别视频号会话状态 %q", result.State)
		}
	}
}

func (c *GreetingClient) report(name, result string, sent bool) {
	if c.options.OnReply != nil {
		c.options.OnReply(name, result, sent)
	}
}
