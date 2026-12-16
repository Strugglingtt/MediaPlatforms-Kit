package wechat

import (
	"context"
	_ "embed"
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

//go:embed greeting.js
var greetingScript string

type GreetingOptions struct {
	BaseDir   string
	ReplyText string
	Headless  bool
	OnReply   func(name, result string, sent bool)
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
	options      GreetingOptions
	mu           sync.RWMutex
	settingsMu   sync.RWMutex
	status       GreetingLoginStatus
	enabled      bool
	replyText    string
	page         *rod.Page
	closeBrowser func()
}

func NewGreetingClient(options GreetingOptions) (*GreetingClient, error) {
	if strings.TrimSpace(options.BaseDir) == "" {
		return nil, errors.New("视频号自动回复缺少账号目录")
	}
	return &GreetingClient{options: options, replyText: options.ReplyText, status: GreetingLoginStatus{Stage: "idle"}}, nil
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

func (c *GreetingClient) EnsureLogin(ctx context.Context) (err error) {
	defer func() {
		if err != nil {
			c.Close()
			c.setStatus(GreetingLoginStatus{Stage: "error", Error: err.Error()})
		}
	}()
	if c.page != nil {
		page := c.page.Context(ctx)
		ready, probeErr := scraper.SafeEval(page, 3*time.Second, greetingScript, "probe", 0, "")
		if probeErr == nil && ready.Value.Get("state").Str() == "ready" {
			c.setStatus(GreetingLoginStatus{Stage: "done", LoggedIn: true})
			return nil
		}
		c.Close()
	}
	c.setStatus(GreetingLoginStatus{Stage: "booting", Busy: true})
	profileDir, err := filepath.Abs(filepath.Join(c.options.BaseDir, "profile"))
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
	State string
	Name  string
}

type greetingSession struct {
	Token    uint
	Name     string
	Action   string
	Text     string
	Deadline time.Time
}

// Run 每次处理一个未读招呼。提交后只等待发送结果，避免网络延迟导致重复点击。
func (c *GreetingClient) Run(ctx context.Context) (err error) {
	defer func() {
		if err != nil && ctx.Err() == nil {
			c.setStatus(GreetingLoginStatus{Stage: "error", Error: err.Error()})
		}
	}()
	if c.page == nil {
		return errors.New("请先登录视频号助手")
	}
	page := c.page.Context(ctx)
	session := greetingSession{Action: "select"}
	var inboxMissingSince time.Time
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		c.settingsMu.RLock()
		if !c.enabled {
			c.settingsMu.RUnlock()
			return nil
		}
		if session.Action == "select" {
			session.Token++
		}
		if session.Action != "confirm" {
			session.Text = strings.TrimSpace(c.replyText)
		}
		if session.Text == "" {
			c.settingsMu.RUnlock()
			return errors.New("自动回复文案为空")
		}
		response, err := scraper.SafeEval(page, 3*time.Second, greetingScript, session.Action, session.Token, session.Text)
		c.settingsMu.RUnlock()
		if err != nil {
			return err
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
			// 页面切换或重新渲染时标签会短暂消失，等待其恢复后继续当前会话。
			if inboxMissingSince.IsZero() {
				inboxMissingSince = time.Now()
			}
			if time.Since(inboxMissingSince) < 12*time.Second {
				continue
			}
			return errors.New("视频号助手私信页面已失效")
		case "selected":
			session.Name, session.Action = result.Name, "submit"
			session.Deadline = time.Now().Add(15 * time.Second)
		case "submitted":
			session.Action = "confirm"
			session.Deadline = time.Now().Add(30 * time.Second)
		case "idle":
			continue
		case "inactive", "waiting":
			if session.Action == "select" || time.Now().Before(session.Deadline) {
				continue
			}
			c.report(session.Name, "等待会话或发送结果超时", false)
			session.Action = "select"
		case "changed", "replied", "draft":
			session.Action = "select"
		case "failed", "sent":
			sent := result.State == "sent"
			message := "平台提示发送失败"
			if sent {
				message = "已回复打招呼消息"
			}
			c.report(session.Name, message, sent)
			session.Action = "select"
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
