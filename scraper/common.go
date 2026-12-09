// Package scraper provides shared browser scraping and result utilities.
package scraper

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	launcherFlags "github.com/go-rod/rod/lib/launcher/flags"
	"github.com/go-rod/rod/lib/proto"
)

func logInfo(v ...interface{})              { log.Println(v...) }
func logErr(v ...interface{})               { log.Println(v...) }
func urlParse(raw string) (*url.URL, error) { return url.Parse(raw) }
func LogInfo(v ...interface{})              { logInfo(v...) }
func LogErr(v ...interface{})               { logErr(v...) }
func UrlParse(raw string) (*url.URL, error) { return urlParse(raw) }

type ScrapeError struct{ msg string }

func (e *ScrapeError) Error() string { return e.msg }
func errf(format string, args ...interface{}) error {
	return &ScrapeError{msg: fmt.Sprintf(format, args...)}
}
func Errf(format string, args ...interface{}) error { return errf(format, args...) }

type Account struct {
	Name       *string `json:"name,omitempty"`
	Followers  *int64  `json:"followers,omitempty"`
	SphID      *string `json:"sph_id,omitempty"`
	ExternalID *string `json:"external_id,omitempty"`
}
type Video struct {
	VideoID     string `json:"video_id"`
	VideoURL    string `json:"video_url,omitempty"`
	Title       string `json:"title"`
	PublishTime string `json:"publish_time"`
	Views       *int64 `json:"views"`
	Likes       *int64 `json:"likes"`
	Comments    *int64 `json:"comments"`
	Shares      *int64 `json:"shares"`
	Favorites   *int64 `json:"favorites"`
}
type Result struct {
	Platform      string        `json:"platform,omitempty"`
	Account       *Account      `json:"account"`
	FetchedAt     string        `json:"fetched_at"`
	VideoCount    int           `json:"video_count"`
	Videos        []*Video      `json:"videos"`
	LoginRequired bool          `json:"login_required,omitempty"`
	QRImage       string        `json:"qr_image,omitempty"`
	QRPath        string        `json:"qr_path,omitempty"`
	Message       string        `json:"message,omitempty"`
	Session       *PendingLogin `json:"-"`
}

const (
	LoginStageWaiting      = "waiting_scan"
	LoginStageVerification = "verification"
	LoginStageScanned      = "scanned"
	LoginStageDone         = "done"
	LoginStageTimeout      = "timeout"
	LoginStageFailed       = "failed"
	LoginStageIdle         = "idle"
)

type PendingLogin struct {
	mu                              sync.RWMutex
	qrImage, qrPath, message, stage string
	verification                    *LoginVerification
	verificationID                  string
	verificationSentAt              time.Time
	verificationErrors              int
	verificationPending             bool
	verificationGap                 bool
	verificationObserved            bool
	verificationSendPending         bool
	verificationSubmit              chan VerificationCommand
	qrRefresh                       chan struct{}
	qrRefreshResult                 chan error
	qrRefreshPending                bool
	started, updatedAt, finished    time.Time
	result                          *Result
	errMsg                          string
	done                            chan struct{}
}

func newPendingLogin(qrImage, qrPath, message string) *PendingLogin {
	return &PendingLogin{qrImage: qrImage, qrPath: qrPath, message: message, stage: LoginStageWaiting, started: time.Now(), updatedAt: time.Now(), done: make(chan struct{}), qrRefresh: make(chan struct{}, 1), qrRefreshResult: make(chan error, 1)}
}
func NewPendingLogin(qrImage, qrPath, message string) *PendingLogin {
	return newPendingLogin(qrImage, qrPath, message)
}

type LoginVerification struct {
	ID                string `json:"verification_id"`
	Method            string `json:"method"`
	Step              string `json:"step"`
	PhoneMasked       string `json:"phone_masked"`
	RetryAfterSeconds int    `json:"retry_after_seconds"`
	CanResend         bool   `json:"can_resend"`
	CanSubmit         bool   `json:"can_submit"`
	CodeLength        int    `json:"code_length"`
	QRCode            string `json:"qr_code,omitempty"`
	Action            string `json:"action,omitempty"`
}

type VerificationCommand struct {
	VerificationID string `json:"verification_id"`
	Action         string `json:"action"`
	Code           string `json:"code,omitempty"`
}

type LoginStatus struct {
	Verification *LoginVerification `json:"verification,omitempty"`
	Platform     string             `json:"platform"`
	Stage        string             `json:"stage"`
	Waiting      bool               `json:"waiting_scan"`
	QRImage      string             `json:"qr_image,omitempty"`
	QRPath       string             `json:"qr_path,omitempty"`
	QRUpdatedAt  string             `json:"qr_updated_at,omitempty"`
	Message      string             `json:"message,omitempty"`
	StartedAt    string             `json:"started_at,omitempty"`
	FinishedAt   string             `json:"finished_at,omitempty"`
	Elapsed      int                `json:"elapsed_seconds"`
	VideoCount   int                `json:"video_count,omitempty"`
	Error        string             `json:"error,omitempty"`
	Result       *Result            `json:"result,omitempty"`
}

func (p *PendingLogin) Status(platform string, includeResult bool) LoginStatus {
	p.mu.RLock()
	defer p.mu.RUnlock()
	st := LoginStatus{Platform: platform, Stage: p.stage, Waiting: p.stage == LoginStageWaiting || p.stage == LoginStageScanned, QRImage: p.qrImage, QRPath: p.qrPath, Message: p.message, StartedAt: p.started.Format("2006-01-02 15:04:05"), Error: p.errMsg}
	if p.verificationGap && p.verificationObserved && p.stage == LoginStageWaiting {
		st.Stage = LoginStageVerification
		st.Waiting = false
		st.QRImage = ""
	}
	if p.verification != nil && !p.verificationGap {
		v := *p.verification
		p.verificationState(&v, time.Now())
		st.Verification = &v
	}
	if !p.updatedAt.IsZero() {
		st.QRUpdatedAt = p.updatedAt.Format("2006-01-02 15:04:05")
	}
	end := p.finished
	if end.IsZero() {
		end = time.Now()
	} else {
		st.FinishedAt = end.Format("2006-01-02 15:04:05")
	}
	st.Elapsed = int(end.Sub(p.started).Seconds())
	if p.result != nil {
		st.VideoCount = p.result.VideoCount
		if includeResult {
			copyResult := *p.result
			copyResult.Session = nil
			if p.result.Account != nil {
				account := *p.result.Account
				if account.Name != nil {
					name := *account.Name
					account.Name = &name
				}
				if account.Followers != nil {
					followers := *account.Followers
					account.Followers = &followers
				}
				if account.SphID != nil {
					sphID := *account.SphID
					account.SphID = &sphID
				}
				copyResult.Account = &account
			}
			copyResult.Videos = make([]*Video, len(p.result.Videos))
			for i, video := range p.result.Videos {
				if video == nil {
					continue
				}
				v := *video
				if v.Views != nil {
					value := *v.Views
					v.Views = &value
				}
				if v.Likes != nil {
					value := *v.Likes
					v.Likes = &value
				}
				if v.Comments != nil {
					value := *v.Comments
					v.Comments = &value
				}
				if v.Shares != nil {
					value := *v.Shares
					v.Shares = &value
				}
				if v.Favorites != nil {
					value := *v.Favorites
					v.Favorites = &value
				}
				copyResult.Videos[i] = &v
			}
			st.Result = &copyResult
		}
	}
	return st
}
func (p *PendingLogin) Stage() string { p.mu.RLock(); defer p.mu.RUnlock(); return p.stage }
func (p *PendingLogin) RequestQRRefresh() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.done:
		return false
	default:
	}
	verificationQR := p.stage == LoginStageVerification && !p.verificationGap && p.verification != nil && p.verification.Method == "qr" && p.verification.Step == "scan"
	if p.stage != LoginStageWaiting && !verificationQR || p.qrRefreshPending || len(p.qrRefreshResult) != 0 {
		return false
	}
	p.qrRefreshPending = true
	p.qrRefresh <- struct{}{}
	return true
}
func (p *PendingLogin) QRRefreshRequests() <-chan struct{} { return p.qrRefresh }
func (p *PendingLogin) QRRefreshResults() <-chan error     { return p.qrRefreshResult }
func (p *PendingLogin) CompleteQRRefresh(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.qrRefreshPending {
		return
	}
	p.qrRefreshPending = false
	p.qrRefreshResult <- err
}
func (p *PendingLogin) verificationState(v *LoginVerification, now time.Time) {
	if v.Method != "sms" {
		return
	}
	pageOwnsCooldown := v.RetryAfterSeconds > 0 || v.CanResend
	if !pageOwnsCooldown && !p.verificationSentAt.IsZero() {
		wait := 60*time.Second - now.Sub(p.verificationSentAt)
		if wait > 0 {
			v.RetryAfterSeconds = int((wait + time.Second - 1) / time.Second)
			v.CanResend = false
		}
	}
	if !p.verificationSentAt.IsZero() && now.Sub(p.verificationSentAt) >= 5*time.Minute && v.Step != "submitted" {
		v.CanSubmit = false
		v.Step = "expired"
	}
	if v.RetryAfterSeconds > 0 {
		v.CanResend = false
	}
	if p.verificationErrors >= 5 {
		v.CanSubmit = false
		v.Step = "locked"
	}
	if p.verificationSendPending {
		v.CanResend = false
	}
	if p.verificationPending || p.verificationGap {
		v.CanSubmit = false
		v.CanResend = false
	}
}
func (p *PendingLogin) SetVerification(v *LoginVerification) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if v == nil {
		p.verificationGap = true
		if p.stage == LoginStageVerification {
			p.stage = LoginStageWaiting
		}
		return
	}
	p.verificationGap = false
	p.verificationObserved = true
	vCopy := *v
	newSession := p.verificationID == "" || p.verification != nil && p.verification.Method != vCopy.Method || p.verification != nil && p.verification.Method == "choice" && vCopy.Method == "sms"
	if newSession {
		id := make([]byte, 32)
		if _, err := rand.Read(id); err != nil {
			p.stage = LoginStageFailed
			p.errMsg = "验证码会话生成失败"
			return
		}
		p.verificationID = hex.EncodeToString(id)
		p.verificationSentAt = time.Time{}
		p.verificationErrors = 0
		p.verificationPending = false
		p.verificationSendPending = false
		if vCopy.Method == "sms" {
			if vCopy.Step == "send" {
				p.message = "已进入短信验证页，请发送验证码"
			} else {
				p.message = "已进入短信验证码输入页，请输入收到的验证码"
			}
		}
	}
	vCopy.ID = p.verificationID
	if p.verification != nil {
		if p.verification.Step == "selected" && vCopy.Method == "choice" {
			vCopy.Step = "selected"
		}
		if p.verification.Step == "submitted" && vCopy.Step != "error" {
			vCopy.Step = "submitted"
			vCopy.CanSubmit = false
		}
		if !p.verificationSentAt.IsZero() && vCopy.Step == "send" && !p.verificationSendPending {
			vCopy.Step = "code"
			vCopy.CanSubmit = false
		}
	}
	if p.verificationSendPending && (vCopy.Step == "code" || vCopy.Step == "error") {
		p.verificationSentAt = time.Now()
		p.verificationErrors = 0
		p.verificationSendPending = false
	}
	if vCopy.Step == "error" && p.verification != nil && p.verification.Step == "submitted" {
		p.verificationErrors++
	}
	if newSession && vCopy.Method == "sms" && (vCopy.Step == "code" || vCopy.Step == "error") {
		p.verificationSentAt = time.Now()
	}
	if vCopy.Method == "sms" && vCopy.PhoneMasked != "" && !regexp.MustCompile(`^1\d{2}\*{3,8}\d{2,4}$`).MatchString(vCopy.PhoneMasked) {
		vCopy.PhoneMasked = ""
	}
	p.verification = &vCopy
	if p.verificationErrors >= 5 && vCopy.Method == "sms" {
		p.verification.Step = "locked"
		p.verification.CanSubmit = false
	}
	v.ID = vCopy.ID
	p.stage = LoginStageVerification
	if p.verificationSubmit == nil {
		p.verificationSubmit = make(chan VerificationCommand, 1)
	}
}
func (p *PendingLogin) SubmitVerification(cmd VerificationCommand) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.done:
		return false
	default:
	}
	if p.verificationSubmit == nil || p.verification == nil || p.stage != LoginStageVerification || p.verificationGap || cmd.VerificationID == "" || cmd.VerificationID != p.verificationID || p.verificationPending || cmd.Code != "" && cmd.Action != "submit" {
		return false
	}
	v := *p.verification
	p.verificationState(&v, time.Now())
	switch cmd.Action {
	case "select_sms":
		if v.Method != "choice" || v.Step != "select_sms" || v.Action != "select_sms" {
			return false
		}
	case "send":
		if v.Method != "sms" || v.Step != "send" || !v.CanResend {
			return false
		}
	case "resend":
		if v.Method != "sms" || (v.Step != "code" && v.Step != "error" && v.Step != "expired" && v.Step != "locked") || !v.CanResend {
			return false
		}
	case "submit":
		if v.Method != "sms" || (v.Step != "code" && v.Step != "error") || !v.CanSubmit || len(cmd.Code) < 4 || len(cmd.Code) > 8 || !regexp.MustCompile(`^\d+$`).MatchString(cmd.Code) || v.CodeLength > 0 && len(cmd.Code) != v.CodeLength {
			return false
		}
	default:
		return false
	}
	select {
	case p.verificationSubmit <- cmd:
		p.verificationPending = true
		return true
	default:
		return false
	}
}
func (p *PendingLogin) CompleteVerification(cmd VerificationCommand, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.verification == nil || p.verificationID != cmd.VerificationID {
		return
	}
	p.verificationPending = false
	if err != nil {
		p.message = err.Error()
		return
	}
	switch cmd.Action {
	case "send", "resend":
		p.verificationSendPending = true
	case "select_sms":
		p.verification.Step = "selected"
		p.message = "已选择接收短信验证码，正在等待验证码输入页"
	case "submit":
		p.verification.Step = "submitted"
		p.verification.CanSubmit = false
	}
}
func (p *PendingLogin) VerificationCommands() <-chan VerificationCommand {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.verificationSubmit
}

const smsChoiceContextJS = `
  const norm = s => (s || '').replace(/\s+/g, '').trim();
  const titles = ['身份验证', '安全验证', '双重校验', '二次验证'];
  const otherLabels = ['手机刷脸验证', '刷脸验证', '验证登录密码', '密码验证', '发送短信验证'];
  const smsLabels = ['接收短信验证码', '接收验证码', '短信验证码验证'];
  const visible = e => {
    for (let node = e; node; node = node.parentElement || (node.getRootNode().host || null)) {
      const s = getComputedStyle(node);
      if (s.visibility === 'hidden' || s.display === 'none' || Number(s.opacity) === 0) return false;
    }
    const r = e.getBoundingClientRect();
    return r.width > 0 && r.height > 0 || getComputedStyle(e).display === 'contents';
  };
  const textCache = new WeakMap();
  const text = e => {
    if (textCache.has(e)) return textCache.get(e);
    const value = norm([...e.childNodes].map(node => node.nodeType === 3 ? node.textContent : node.nodeType === 1 && visible(node) ? text(node) : '').join(''));
    textCache.set(e, value);
    return value;
  };
  const roots = [document];
  for (let i = 0; i < roots.length; i++) {
    for (const e of roots[i].querySelectorAll('*')) if (e.shadowRoot) roots.push(e.shadowRoot);
  }
  const elements = roots.flatMap(root => [...root.querySelectorAll('*')].filter(visible));
  const hasVisibleLabel = labels => elements.some(e => labels.some(label => text(e).includes(label)));
  const choice = hasVisibleLabel(titles) && hasVisibleLabel(otherLabels) && hasVisibleLabel(smsLabels);
`

const selectSMSVerificationJS = `() => {` + smsChoiceContextJS + `
  if (!choice) return {found: false, reason: '未找到校验标题及可见的验证方式选项'};
  const label = e => norm(e.innerText || text(e));
  const leaf = elements.find(e => smsLabels.includes(label(e)) && ![...e.children].some(child => visible(child) && smsLabels.includes(label(child))));
  if (!leaf) return {found: false, reason: '未找到可操作的短信验证选项'};
  const verificationRow = leaf.closest('[class*="uc_verification_component_list_item"]');
  let target = verificationRow && visible(verificationRow) && !otherLabels.some(label => text(verificationRow).includes(label)) ? verificationRow : leaf;
  if (target === leaf) for (let p = leaf.parentElement; p; p = p.parentElement) {
    const content = text(p);
    if (titles.some(label => content.includes(label)) || otherLabels.some(label => content.includes(label))) break;
    target = p;
    if (p.matches('button, a, [role="button"], [onclick]') ||
        p.parentElement && [...p.parentElement.children].some(sibling => sibling !== p && visible(sibling) && otherLabels.some(label => text(sibling).includes(label)))) break;
  }
  if (!visible(target) || target.matches(':disabled, [aria-disabled="true"]')) return {found: false, reason: '短信验证选项不可点击'};
  for (const root of roots) for (const e of root.querySelectorAll('[data-mpk-sms-choice]')) e.removeAttribute('data-mpk-sms-choice');
  for (const root of roots) for (const e of root.querySelectorAll('[data-mpk-sms-label]')) e.removeAttribute('data-mpk-sms-label');
  target.setAttribute('data-mpk-sms-choice', '');
  leaf.setAttribute('data-mpk-sms-label', '');
  return {found: true, reason: ''};
}`

const smsVerificationChoiceVisibleJS = `() => {` + smsChoiceContextJS + `return choice; }`

const selectedSMSOptionJS = `() => {
  const roots = [document];
  for (let i = 0; i < roots.length; i++) {
    const selected = roots[i].querySelector('[data-mpk-sms-choice]');
    if (selected) return selected;
    for (const e of roots[i].querySelectorAll('*')) if (e.shadowRoot) roots.push(e.shadowRoot);
  }
  return null;
}`

const selectedSMSLabelJS = `() => {
  const roots = [document];
  for (let i = 0; i < roots.length; i++) {
    const selected = roots[i].querySelector('[data-mpk-sms-label]');
    if (selected) return selected;
    for (const e of roots[i].querySelectorAll('*')) if (e.shadowRoot) roots.push(e.shadowRoot);
  }
  return null;
}`

const clickSelectedSMSOptionJS = `() => {
  const selected = document.querySelector('[data-mpk-sms-choice]');
  if (!selected || !selected.matches('[class*="uc_verification_component_list_item"]') ||
      !/^接收(?:短信)?验证码$/.test((selected.innerText || '').replace(/\s+/g, ''))) return false;
  const r = selected.getBoundingClientRect();
  const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
  if (!hit || !selected.contains(hit)) return false;
  selected.click();
  return true;
}`

const selectedSMSArrowJS = `() => {
  const roots = [document];
  for (let i = 0; i < roots.length; i++) {
    const target = roots[i].querySelector('[data-mpk-sms-choice]');
    const label = roots[i].querySelector('[data-mpk-sms-label]');
    if (target && label) {
      const r = target.getBoundingClientRect();
      if (r.width < label.getBoundingClientRect().width + 50) return null;
      const hit = roots[i].elementFromPoint(r.right - Math.min(20, r.width / 8), r.top + r.height / 2);
      if (!hit || hit === target || !target.contains(hit)) return null;
      const arrow = hit.closest('button, a, [role="button"], [onclick]');
      if (!arrow || arrow === target || !target.contains(arrow) || arrow.contains(label)) return null;
      arrow.setAttribute('data-mpk-sms-arrow', '');
      return arrow;
    }
    for (const e of roots[i].querySelectorAll('*')) if (e.shadowRoot) roots.push(e.shadowRoot);
  }
  return null;
}`

const smsChoiceClickWatchJS = `() => {
  if (document.__mpkSMSClickWatch) return true;
  document.__mpkSMSClickWatch = [];
  document.addEventListener('click', e => {
    document.__mpkSMSClickWatch.push({trusted: e.isTrusted, tag: e.target?.tagName?.toLowerCase() || '',
      choice: !!e.target?.closest?.('[data-mpk-sms-choice]'), x: Math.round(e.clientX), y: Math.round(e.clientY)});
    if (document.__mpkSMSClickWatch.length > 6) document.__mpkSMSClickWatch.shift();
  }, true);
  return true;
}`

const smsChoiceClickEventsJS = `() => document.__mpkSMSClickWatch || []`

const smsChoiceClickDetailsJS = `() => {
  const roots = [document];
  let e = null;
  for (let i = 0; i < roots.length && !e; i++) {
    e = roots[i].querySelector('[data-mpk-sms-choice]');
    for (const node of roots[i].querySelectorAll('*')) if (node.shadowRoot) roots.push(node.shadowRoot);
  }
  const r = e?.getBoundingClientRect();
  const x = r ? Math.round(r.left + r.width / 2) : 0;
  const y = r ? Math.round(r.top + r.height / 2) : 0;
  const hit = r ? document.elementFromPoint(x, y) : null;
  return {width: innerWidth, height: innerHeight, scrollY: Math.round(scrollY), x, y,
    hit: hit ? hit.tagName.toLowerCase() : 'none', hitChoice: !!(e && hit && (e === hit || e.contains(hit))),
    clicks: document.__mpkSMSClickWatch || []};
}`

// SMSVerificationChoiceVisible reports whether the identity-verification method page is still shown.
func SMSVerificationChoiceVisible(page *rod.Page) bool {
	for _, fr := range ListFrames(page) {
		var visible bool
		if EvalJSON(fr, smsVerificationChoiceVisibleJS, &visible) && visible {
			return true
		}
	}
	return false
}
func DetectSMSVerificationChoice(page *rod.Page) *LoginVerification {
	if SMSVerificationChoiceVisible(page) {
		return &LoginVerification{Method: "choice", Step: "select_sms", Action: "select_sms"}
	}
	return nil
}

// SelectSMSVerification only chooses the SMS reception method on the identity-verification choice page.
func SelectSMSVerification(page *rod.Page) bool {
	clicked, _ := SelectSMSVerificationState(page)
	return clicked
}

// SelectSMSVerificationState confirms that clicking SMS reception leaves the choice page.
func SelectSMSVerificationState(page *rod.Page) (bool, string) {
	if !SMSVerificationChoiceVisible(page) {
		return false, "身份验证选择页不可见"
	}
	reason := "未找到可操作的短信验证选项"
	for _, fr := range ListFrames(page) {
		var res struct {
			Found  bool   `json:"found"`
			Reason string `json:"reason"`
		}
		if EvalJSON(fr, selectSMSVerificationJS, &res) {
			if res.Found {
				// This creator-center row responds to a DOM click even when headless
				// Chrome never delivers its mouse event to the page.
				var clicked bool
				if EvalJSON(fr, clickSelectedSMSOptionJS, &clicked) && clicked {
					if waitForSMSVerification(page, 3*time.Second) {
						return true, ""
					}
					return false, "已点击接收短信验证码，但页面未出现可见的验证码输入框"
				}
				var watching bool
				EvalJSON(fr, smsChoiceClickWatchJS, &watching)
				clickEvents := make([]json.RawMessage, 0, 4)
				recordClicks := func() {
					var events []json.RawMessage
					if EvalJSON(fr, smsChoiceClickEventsJS, &events) && len(events) > 0 {
						clickEvents = append(clickEvents, events...)
						EvalJSON(fr, `() => { document.__mpkSMSClickWatch = []; return true }`, &watching)
					}
				}
				option, err := fr.Timeout(3 * time.Second).ElementByJS(&rod.EvalOptions{JS: selectedSMSOptionJS})
				if err != nil {
					reason = "短信验证选项已消失: " + err.Error()
					continue
				}
				if err := option.Timeout(3*time.Second).Click(proto.InputMouseButtonLeft, 1); err != nil {
					reason = "点击短信验证选项失败: " + err.Error()
					continue
				}
				recordClicks()
				if len(clickEvents) == 0 && SMSVerificationChoiceVisible(page) {
					if err := option.Timeout(3 * time.Second).Tap(); err == nil {
						recordClicks()
					}
				}
				if waitForSMSVerification(page, 4*time.Second) {
					return true, ""
				}
				if SMSVerificationChoiceVisible(page) {
					if label, err := fr.Timeout(3 * time.Second).ElementByJS(&rod.EvalOptions{JS: selectedSMSLabelJS}); err == nil {
						if err := label.Timeout(3*time.Second).Click(proto.InputMouseButtonLeft, 1); err == nil {
							recordClicks()
							if waitForSMSVerification(page, 2*time.Second) {
								return true, ""
							}
						}
					}
				}
				if SMSVerificationChoiceVisible(page) {
					if arrow, err := fr.Timeout(3 * time.Second).ElementByJS(&rod.EvalOptions{JS: selectedSMSArrowJS}); err == nil {
						if err := arrow.Timeout(3*time.Second).Click(proto.InputMouseButtonLeft, 1); err == nil {
							recordClicks()
							if waitForSMSVerification(page, 2*time.Second) {
								return true, ""
							}
						}
					}
				}
				var details struct {
					Width     int    `json:"width"`
					Height    int    `json:"height"`
					ScrollY   int    `json:"scrollY"`
					X         int    `json:"x"`
					Y         int    `json:"y"`
					Hit       string `json:"hit"`
					HitChoice bool   `json:"hitChoice"`
					Clicks    []struct {
						Trusted bool   `json:"trusted"`
						Tag     string `json:"tag"`
						Choice  bool   `json:"choice"`
						X       int    `json:"x"`
						Y       int    `json:"y"`
					} `json:"clicks"`
				}
				EvalJSON(fr, smsChoiceClickDetailsJS, &details)
				clicks, _ := json.Marshal(clickEvents)
				reason = fmt.Sprintf("已点击接收短信验证码，但未进入短信验证页（视口 %dx%d、滚动 %d、选项中心 %d,%d、命中 %s、命中选项 %t、点击事件 %s）", details.Width, details.Height, details.ScrollY, details.X, details.Y, details.Hit, details.HitChoice, clicks)
				continue
			}
			if res.Reason != "" {
				reason = res.Reason
			}
		}
	}
	return false, reason
}

func waitForSMSVerification(page *rod.Page, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if verification := DetectPhoneVerification(page, "douyin"); verification != nil && verification.Method == "sms" {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

const smsSendButtonJS = `const norm=e=>(e.innerText||e.textContent||'').replace(/\s+/g,'').trim(); const resendLabel=/^(重新发送|重新发送验证码|再次发送)$/; const sendLabel=/^(点击手机接收验证码|发送验证码|获取验证码|发送短信验证)$/; const choose= (buttons,re)=>{const matches=buttons.filter(e=>re.test(norm(e)));return matches.find(e=>e.matches('button,a,[role=button],[onclick]')||getComputedStyle(e).cursor==='pointer')||matches.find(e=>![...e.children].some(c=>norm(c)===norm(e)))||matches[0]}; const sendButton=buttons=>choose(buttons,resendLabel)||choose(buttons,sendLabel);`

func DetectPhoneVerification(page *rod.Page, platform string) *LoginVerification {
	var info struct {
		Found  bool   `json:"found"`
		Step   string `json:"step"`
		Phone  string `json:"phone"`
		Length int    `json:"length"`
		Resend bool   `json:"resend"`
		Retry  int    `json:"retry"`
	}
	js := `() => {
  const t=(document.body?.innerText||'');
  if(!/身份验证|安全验证|短信验证码已发送|短信已发送至|验证码已发送至/.test(t) && !/\b1\d{2}\*{3,8}\d{2,4}(?![\d*])/.test(t)) return {found:false};
  const visible=e=>{if(e.disabled||e.getAttribute('aria-disabled')==='true')return false;for(let n=e;n;n=n.parentElement||(n.getRootNode().host||null)){const s=getComputedStyle(n);if(s.display==='none'||s.visibility==='hidden'||Number(s.opacity)===0)return false}const r=e.getBoundingClientRect();if(!r.width||!r.height)return false;return [0.25,0.5,0.75].some(f=>{const x=r.left+r.width*f,y=r.top+r.height/2,top=document.elementFromPoint(x,y);return top&&(top===e||e.contains(top)||top.contains(e))})};
  const inputs=[...document.querySelectorAll('input')].filter(visible);
  const code=inputs.find(e=>/验证码|短信|code/i.test((e.placeholder||'')+' '+(e.name||'')+' '+(e.getAttribute('aria-label')||'')) && e.closest('[class*="second_verify_panel"]')) || inputs.find(e=>/验证码|短信|code/i.test((e.placeholder||'')+' '+(e.name||'')+' '+(e.getAttribute('aria-label')||'')));
  if (document.querySelector('[class*="second_verify_panel"]') && !code) return {found:false};
  const buttons=[...document.querySelectorAll('*')].filter(visible);
  ` + smsSendButtonJS + `
  const send=sendButton(buttons);
  const retryMatch=buttons.map(e=>(e.innerText||e.textContent||'').trim().match(/(?:^|[^0-9])(\d{1,3})\s*(?:秒|s)\s*后\s*(?:可\s*)?(?:重新发送|再次发送)/i)).find(Boolean);
  const retry=retryMatch?Number(retryMatch[1]):0;
  const m=t.match(/\b1\d{2}\*{3,8}\d{2,4}(?![\d*])/);
  if(code && /验证码|短信|手机|验证/.test(t)) { const invalid=/验证码.{0,6}(错误|无效|不正确)|(?:错误|无效|不正确).{0,6}验证码/.test(t); return {found:true,step:invalid?'error':'code',phone:m?m[0]:'',length:Number(code.maxLength)>0?Number(code.maxLength):6,resend:!!send&&retry===0,retry}; }
  if(send||retry>0) return {found:true,step:'send',phone:m?m[0]:'',resend:!!send&&retry===0,retry};
  return {found:false}
}`
	for _, fr := range ListFrames(page) {
		if EvalJSON(fr, js, &info) && info.Found {
			if platform == "douyin" && info.Step == "send" && SMSVerificationChoiceVisible(page) {
				return nil
			}
			return &LoginVerification{Method: "sms", Step: info.Step, PhoneMasked: info.Phone, CodeLength: info.Length, RetryAfterSeconds: info.Retry, CanSubmit: info.Step == "code" || info.Step == "error", CanResend: info.Resend}
		}
	}
	return nil
}
func ApplyVerification(page *rod.Page, cmd VerificationCommand) error {
	if cmd.Action != "submit" && cmd.Action != "resend" && cmd.Action != "send" {
		return errf("不支持的验证码操作")
	}
	if cmd.Action == "submit" && (len(cmd.Code) < 4 || len(cmd.Code) > 8 || !regexp.MustCompile(`^\d+$`).MatchString(cmd.Code)) {
		return errf("验证码格式无效")
	}
	if SMSVerificationChoiceVisible(page) {
		return errf("当前仍在身份验证方式选择页")
	}
	for _, fr := range ListFrames(page) {
		var mode string
		js := `(payload) => {
  const visible=e=>{if(!e.getClientRects().length||e.disabled||e.getAttribute('aria-disabled')==='true')return false;for(let n=e;n;n=n.parentElement||(n.getRootNode().host||null)){const s=getComputedStyle(n);if(s.display==='none'||s.visibility==='hidden'||Number(s.opacity)===0)return false}const r=e.getBoundingClientRect();return [0.25,0.5,0.75].some(f=>{const top=document.elementFromPoint(r.left+r.width*f,r.top+r.height/2);return top&&(top===e||e.contains(top)||top.contains(e))})};
  const normText=e=>(e.innerText||e.textContent||'').replace(/\s+/g,'').trim();
  const inputs=[...document.querySelectorAll('input')].filter(visible);
  const code=inputs.find(e=>/验证码|短信|code/i.test((e.placeholder||'')+' '+(e.name||'')+' '+(e.getAttribute('aria-label')||'')) && e.closest('[class*="second_verify_panel"]')) || inputs.find(e=>/验证码|短信|code/i.test((e.placeholder||'')+' '+(e.name||'')+' '+(e.getAttribute('aria-label')||'')));
  const buttons=[...document.querySelectorAll('*')].filter(visible);
  ` + smsSendButtonJS + `
  const mark=e=>{for(const old of document.querySelectorAll('[data-mpk-verification-action]'))old.removeAttribute('data-mpk-verification-action');e.setAttribute('data-mpk-verification-action','');return true};
  if(payload.action==='resend'||payload.action==='send'){const b=payload.action==='send'?buttons.find(e=>sendLabel.test(normText(e))):sendButton(buttons);if(!b)return '';mark(b);return 'mouse'}
  if(!code)return '';
  const submitLabels=['验证','确认','确定','提交','登录','确认验证','提交验证'];
  const scope=code.closest('[class*="second_verify_panel"]')||document;
  const candidates=[...scope.querySelectorAll('*')].filter(e=>visible(e)&&submitLabels.includes(normText(e)));
  const b=candidates.find(e=>e.matches('button,[role=button],a,[onclick]'))||candidates.find(e=>![...e.children].some(c=>visible(c)&&submitLabels.includes(normText(c))))||candidates[0];
  if(!b)return '';
  const setter=Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set;
  setter.call(code,payload.code);
  code.dispatchEvent(new Event('input',{bubbles:true}));
  code.dispatchEvent(new Event('change',{bubbles:true}));
  if (payload.action==='submit' && code.closest('[class*="second_verify_panel"]')) {
    mark(b);
    return 'dom'
  }
  mark(b);
  return 'mouse'
}`
		if EvalJSON(fr, js, &mode, map[string]string{"action": cmd.Action, "code": cmd.Code}) && mode != "" {
			if mode == "dom" {
				time.Sleep(200 * time.Millisecond)
				var clicked bool
				if EvalJSON(fr, `() => {
  const panel=document.querySelector('[class*="second_verify_panel"]');
  if(!panel)return false;
  const labels=['验证','确认','确定','提交','登录','确认验证','提交验证'];
  const norm=e=>(e.innerText||e.textContent||'').replace(/\s+/g,'').trim();
  const marked=panel.querySelector('[data-mpk-verification-action]');
  const candidates=[...panel.querySelectorAll('*')].filter(e=>labels.includes(norm(e)));
  const b=marked&&marked.isConnected?marked:candidates.find(e=>e.matches('button,[role=button],a,[onclick]'))||candidates.find(e=>![...e.children].some(c=>labels.includes(norm(c))))||candidates[0];
  if(!b||b.disabled||b.getAttribute('aria-disabled')==='true')return false;
  b.click();return true;
}`, &clicked) && clicked {
					return nil
				}
				return errf("验证码已输入，但页面上的验证按钮不可点击")
			}
			action, err := fr.Timeout(3 * time.Second).Element("[data-mpk-verification-action]")
			if err != nil {
				return errf("验证码操作控件已消失: %v", err)
			}
			if err := action.Timeout(3*time.Second).Click(proto.InputMouseButtonLeft, 1); err != nil {
				return errf("真实点击验证码操作控件失败: %v", err)
			}
			if cmd.Action == "resend" {
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					if v := DetectPhoneVerification(page, "douyin"); v != nil && v.RetryAfterSeconds > 0 {
						return nil
					}
					time.Sleep(100 * time.Millisecond)
				}
				return errf("已点击重新发送，但页面没有出现新的发送倒计时")
			}
			return nil
		}
	}
	return errf("未找到可操作的验证码表单")
}
func (p *PendingLogin) setStage(stage, message string) {
	p.mu.Lock()
	p.stage = stage
	if message != "" {
		p.message = message
	}
	p.mu.Unlock()
}
func (p *PendingLogin) SetStage(stage, message string) {
	p.setStage(stage, message)
	if stage == LoginStageWaiting || stage == LoginStageVerification {
		p.mu.Lock()
		if stage == LoginStageWaiting {
			p.verificationGap = false
			p.verificationObserved = false
		} else {
			p.verificationObserved = true
		}
		p.mu.Unlock()
	}
}
func (p *PendingLogin) setResult(res *Result, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.finished = time.Now()
	if err != nil {
		p.stage = LoginStageFailed
		p.errMsg = err.Error()
		p.message = "扫码成功，但采集数据失败: " + err.Error()
	} else {
		p.stage = LoginStageDone
		p.result = res
		p.message = "扫码登录成功，数据已在同一浏览器会话内采集完成"
		if res != nil && res.Message != "" {
			p.message = res.Message
		}
	}
}
func (p *PendingLogin) SetResult(res *Result, err error) { p.setResult(res, err) }
func (p *PendingLogin) setOutcome(stage, message string) {
	p.mu.Lock()
	p.stage = stage
	p.finished = time.Now()
	p.message = message
	p.mu.Unlock()
}
func (p *PendingLogin) SetOutcome(stage, message string) { p.setOutcome(stage, message) }
func (p *PendingLogin) QR() (image, path, message string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.qrImage, p.qrPath, p.message
}
func (p *PendingLogin) updateQR(image, message string) {
	p.mu.Lock()
	p.qrImage = image
	p.verification = nil
	p.verificationID = ""
	p.verificationGap = false
	p.verificationObserved = false
	if message != "" {
		p.message = message
	}
	p.updatedAt = time.Now()
	p.mu.Unlock()
}
func (p *PendingLogin) UpdateQR(image, message string) { p.updateQR(image, message) }
func (p *PendingLogin) UpdatedAt() time.Time           { p.mu.RLock(); defer p.mu.RUnlock(); return p.updatedAt }
func (p *PendingLogin) Done() <-chan struct{}          { return p.done }
func (p *PendingLogin) finish() {
	select {
	case <-p.done:
	default:
		close(p.done)
	}
}
func (p *PendingLogin) Finish() { p.finish() }
func loginWaitDuration() time.Duration {
	if v := os.Getenv("LOGIN_WAIT_SECONDS"); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return 10 * time.Minute
}
func LoginWaitDuration() time.Duration { return loginWaitDuration() }
func QRDataURL(bin []byte) string {
	if len(bin) == 0 {
		return ""
	}
	mime := "image/png"
	if len(bin) >= 3 && bin[0] == 0xff && bin[1] == 0xd8 && bin[2] == 0xff {
		mime = "image/jpeg"
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(bin)
}
func nowStr() string { return time.Now().Format("2006-01-02 15:04:05") }
func NowStr() string { return nowStr() }

const dyNumber = `(\d[\d,]*(?:\.\d+)?\s*[万亿]?)`
const DyNumber = dyNumber

var dyNumFull = regexp.MustCompile(`^\s*` + dyNumber + `\s*$`)

func parseNumber(value string) *int64 {
	if value == "" {
		return nil
	}
	m := dyNumFull.FindStringSubmatch(value)
	if m == nil {
		return nil
	}
	s := strings.NewReplacer(",", "", " ", "").Replace(m[1])
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "亿"):
		mult, s = 1e8, strings.TrimSuffix(s, "亿")
	case strings.HasSuffix(s, "万"):
		mult, s = 1e4, strings.TrimSuffix(s, "万")
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil
	}
	v := int64(f * mult)
	return &v
}
func ParseNumber(value string) *int64 { return parseNumber(value) }

var intNumRe = regexp.MustCompile(`([\d.]+)\s*([万亿]?)`)

func toInt(text string) int64 {
	if text == "" {
		return 0
	}
	m := intNumRe.FindStringSubmatch(strings.NewReplacer(",", "", " ", "").Replace(text))
	if m == nil {
		return 0
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	switch m[2] {
	case "万":
		n *= 10000
	case "亿":
		n *= 100000000
	}
	return int64(n)
}
func ToInt(text string) int64 { return toInt(text) }

var dateRe = regexp.MustCompile(`^(\d{4})年(\d{1,2})月(\d{1,2})日\s*(\d{1,2}):(\d{2})$`)

func normalizeTime(text string) string {
	t := strings.TrimSpace(text)
	m := dateRe.FindStringSubmatch(t)
	if m == nil {
		return t
	}
	atoi := func(s string) int { v, _ := strconv.Atoi(s); return v }
	return fmt.Sprintf("%s-%02d-%02d %02d:%s", m[1], atoi(m[2]), atoi(m[3]), atoi(m[4]), m[5])
}
func NormalizeTime(text string) string { return normalizeTime(text) }
func WriteStatus(path, platform string, loginRequired bool, message string) {
	if path == "" {
		return
	}
	payload := map[string]interface{}{"login_required": loginRequired, "message": message, "updated_at": nowStr()}
	if platform != "" {
		payload["platform"] = platform
	}
	if dir := filepath.Dir(path); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(path, data, 0o644)
}
func ReadStatus(path string) (bool, string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, ""
	}
	var st struct {
		LoginRequired bool   `json:"login_required"`
		Message       string `json:"message"`
	}
	if json.Unmarshal(data, &st) != nil {
		return false, ""
	}
	return st.LoginRequired, st.Message
}

type storedCookie struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain"`
	Path     string  `json:"path"`
	Expires  float64 `json:"expires,omitempty"`
	HTTPOnly bool    `json:"httpOnly"`
	Secure   bool    `json:"secure"`
	SameSite string  `json:"sameSite,omitempty"`
}
type StoredCookie = storedCookie
type localStorageItem struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}
type LocalStorageItem = localStorageItem
type originStorage struct {
	Origin       string             `json:"origin"`
	LocalStorage []localStorageItem `json:"localStorage"`
}
type OriginStorage = originStorage
type StorageState struct {
	Cookies []StoredCookie  `json:"cookies"`
	Origins []OriginStorage `json:"origins"`
}
type storageState = StorageState

var extSameSiteMap = map[string]string{"no_restriction": "None", "none": "None", "lax": "Lax", "strict": "Strict", "unspecified": "Lax"}

func str(v interface{}) string  { s, _ := v.(string); return s }
func boolOf(v interface{}) bool { b, _ := v.(bool); return b }
func strDefault(v interface{}, def string) string {
	if s := str(v); s != "" {
		return s
	}
	return def
}
func anyToCookie(m map[string]interface{}) (storedCookie, bool) {
	ck := storedCookie{Name: str(m["name"]), Value: str(m["value"]), Domain: str(m["domain"]), Path: strDefault(m["path"], "/"), Secure: boolOf(m["secure"]), HTTPOnly: boolOf(m["httpOnly"])}
	if e, ok := m["expires"].(float64); ok && e > 0 {
		ck.Expires = e
	} else if e, ok := m["expirationDate"].(float64); ok && e > 0 {
		ck.Expires = e
	}
	ss := strings.ToLower(str(m["sameSite"]))
	if ss != "" {
		ck.SameSite = extSameSiteMap[ss]
		if ck.SameSite == "" {
			ck.SameSite = ss
		}
	}
	return ck, ck.Name != "" && ck.Domain != ""
}
func loadState(path string) (*storageState, error) {
	st := &storageState{Cookies: []storedCookie{}, Origins: []originStorage{}}
	fi, err := os.Stat(path)
	if err != nil || fi.Size() == 0 {
		return st, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return st, nil
	}
	var raw interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, errf("cookie 文件不是有效的 JSON: %s", path)
	}
	switch v := raw.(type) {
	case map[string]interface{}:
		cookies, ok := v["cookies"].([]interface{})
		if !ok {
			return nil, errf("--cookie 必须是独立的 storage_state JSON 文件")
		}
		for _, c := range cookies {
			if m, ok := c.(map[string]interface{}); ok {
				if ck, ok := anyToCookie(m); ok {
					st.Cookies = append(st.Cookies, ck)
				}
			}
		}
		if origins, ok := v["origins"].([]interface{}); ok {
			for _, o := range origins {
				m, ok := o.(map[string]interface{})
				if !ok {
					continue
				}
				origin := originStorage{Origin: str(m["origin"])}
				if items, ok := m["localStorage"].([]interface{}); ok {
					for _, it := range items {
						if im, ok := it.(map[string]interface{}); ok {
							origin.LocalStorage = append(origin.LocalStorage, localStorageItem{Name: str(im["name"]), Value: str(im["value"])})
						}
					}
				}
				if origin.Origin != "" && len(origin.LocalStorage) > 0 {
					st.Origins = append(st.Origins, origin)
				}
			}
		}
	case []interface{}:
		for _, c := range v {
			if m, ok := c.(map[string]interface{}); ok {
				if ck, ok := anyToCookie(m); ok {
					st.Cookies = append(st.Cookies, ck)
				}
			}
		}
	default:
		return nil, errf("无法识别的 cookie 文件格式: %s", path)
	}
	return st, nil
}
func LoadState(path string) (*StorageState, error) { return loadState(path) }
func sameSiteToProto(s string) proto.NetworkCookieSameSite {
	switch s {
	case "Strict":
		return proto.NetworkCookieSameSiteStrict
	case "None":
		return proto.NetworkCookieSameSiteNone
	default:
		return proto.NetworkCookieSameSiteLax
	}
}
func protoToSameSite(s proto.NetworkCookieSameSite) string {
	switch s {
	case proto.NetworkCookieSameSiteStrict:
		return "Strict"
	case proto.NetworkCookieSameSiteNone:
		return "None"
	default:
		return "Lax"
	}
}
func (s *StorageState) toRodCookies() []*proto.NetworkCookieParam {
	var out []*proto.NetworkCookieParam
	for _, c := range s.Cookies {
		p := &proto.NetworkCookieParam{Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path, Secure: c.Secure, HTTPOnly: c.HTTPOnly, SameSite: sameSiteToProto(c.SameSite)}
		if c.Expires > 0 {
			p.Expires = proto.TimeSinceEpoch(c.Expires)
		}
		out = append(out, p)
	}
	return out
}
func (s *StorageState) ToRodCookies() []*proto.NetworkCookieParam { return s.toRodCookies() }
func captureOrigins(b *rod.Browser) []originStorage {
	seen := map[string]bool{}
	var out []originStorage
	pages, err := b.Pages()
	if err != nil {
		return out
	}
	for _, p := range pages {
		for _, fr := range listFrames(p) {
			var origin struct {
				Origin string `json:"origin"`
				Data   string `json:"data"`
			}
			if !evalJSON(fr, `() => ({origin: location.origin, data: JSON.stringify(localStorage)})`, &origin) || origin.Origin == "" || origin.Origin == "null" || seen[origin.Origin] {
				continue
			}
			var items []localStorageItem
			if json.Unmarshal([]byte(origin.Data), &items) != nil || len(items) == 0 {
				continue
			}
			seen[origin.Origin] = true
			out = append(out, originStorage{Origin: origin.Origin, LocalStorage: items})
		}
	}
	return out
}
func ApplyStorage(b *rod.Browser, st *StorageState) {
	for _, o := range st.Origins {
		p, err := b.Page(proto.TargetCreateTarget{})
		if err != nil {
			continue
		}
		if err := p.Timeout(20 * time.Second).Navigate(o.Origin + "/favicon.ico"); err == nil {
			for _, it := range o.LocalStorage {
				_, _ = safeEval(p, 5*time.Second, `(n, v) => { try { localStorage.setItem(n, v) } catch (e) {} }`, it.Name, it.Value)
			}
		}
		_ = p.Close()
	}
}
func SaveState(b *rod.Browser, path string) error {
	cookies, err := b.GetCookies()
	if err != nil {
		return err
	}
	st := storageState{Cookies: []storedCookie{}, Origins: []originStorage{}}
	for _, c := range cookies {
		st.Cookies = append(st.Cookies, storedCookie{Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path, Expires: float64(c.Expires), HTTPOnly: c.HTTPOnly, Secure: c.Secure, SameSite: protoToSameSite(c.SameSite)})
	}
	if caps := captureOrigins(b); len(caps) > 0 {
		st.Origins = caps
	}
	if dir := filepath.Dir(path); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

var chromeCandidates = []string{
	`C:\Program Files\Google\Chrome\Application\chrome.exe`,
	`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
	`C:\Program Files\Google\Chrome Beta\Application\chrome.exe`,
	`C:\Program Files (x86)\Google\Chrome Beta\Application\chrome.exe`,
	`/usr/bin/google-chrome`, `/usr/bin/google-chrome-stable`, `/usr/bin/chromium`, `/usr/bin/chromium-browser`,
	`/Applications/Google Chrome.app/Contents/MacOS/Google Chrome`,
}

func FindChrome() string {
	if p := strings.TrimSpace(os.Getenv("CHROME_BIN")); p != "" {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	for _, p := range chromeCandidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

type BrowserOptions struct {
	Headless    bool
	Bin         string
	UserAgent   string
	Args        []string
	UserDataDir string
}
type browserOptions = BrowserOptions

func linuxSandboxArgs() []string {
	return []string{"no-sandbox", "disable-setuid-sandbox", "disable-dev-shm-usage", "disable-gpu", "disable-blink-features=AutomationControlled"}
}
func hasDisplay() bool { return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" }
func forceHeadlessIfNoDisplay(opts browserOptions) browserOptions {
	if runtime.GOOS == "linux" && !opts.Headless && !hasDisplay() {
		logInfo("[browser] 当前环境没有图形界面（DISPLAY 未设置），已自动切换为 headless 模式")
		opts.Headless = true
	}
	return opts
}
func launchBrowser(opts browserOptions) (*rod.Browser, error) {
	opts = forceHeadlessIfNoDisplay(opts)
	b, err := launchBrowserOnce(opts)
	if err == nil || opts.UserDataDir == "" {
		return b, err
	}
	if msg := err.Error(); strings.Contains(msg, "Missing X server") || strings.Contains(msg, "DISPLAY") {
		return nil, errf("当前环境没有图形界面，无法以有头模式启动浏览器（容器/无桌面环境请使用 headless=true）: %v", err)
	}
	logInfo("[browser] 启动失败，尝试清理占用配置目录的残留浏览器后重试:", err)
	if n := ReleaseProfile(opts.UserDataDir); n > 0 {
		logInfo("[browser] 已清理残留浏览器进程数:", n)
	}
	time.Sleep(1200 * time.Millisecond)
	return launchBrowserOnce(opts)
}
func LaunchBrowser(opts BrowserOptions) (*rod.Browser, error) {
	if !browserService.startLaunch() {
		return nil, errf("浏览器服务正在关闭")
	}
	defer browserService.launches.Done()
	b, err := launchBrowser(opts)
	if err != nil {
		return nil, err
	}
	browserService.register(b, func() { _ = b.Close() })
	return b, nil
}

func CloseBrowserOnCancel(b *rod.Browser, cancel <-chan struct{}) func() {
	return browserService.closeOnCancel(b, cancel)
}

func closeOnCancel(cancel <-chan struct{}, cleanup func()) func() {
	var once sync.Once
	closed := make(chan struct{})
	closeOnce := func() {
		once.Do(func() {
			cleanup()
			close(closed)
		})
	}
	if cancel != nil {
		go func() {
			select {
			case <-cancel:
				closeOnce()
			case <-closed:
			}
		}()
	}
	return closeOnce
}

func launchBrowserOnce(opts browserOptions) (*rod.Browser, error) {
	l := launcher.New().Headless(opts.Headless).Leakless(false)
	l = l.Set("window-size", "1600,900")
	if !opts.Headless {
		l = l.Set("start-maximized")
	}
	if opts.Bin != "" {
		l = l.Bin(opts.Bin)
	} else if bin := FindChrome(); bin != "" {
		l = l.Bin(bin)
	}
	args := opts.Args
	if runtime.GOOS == "linux" {
		args = append(linuxSandboxArgs(), args...)
	}
	if opts.UserAgent != "" {
		l = l.Set("user-agent", opts.UserAgent)
	}
	if opts.UserDataDir != "" {
		l = l.Set("user-data-dir", opts.UserDataDir)
	}
	seen := map[string]bool{}
	for _, a := range args {
		if i := strings.IndexByte(a, '='); i >= 0 {
			if seen[a[:i]] {
				continue
			}
			seen[a[:i]] = true
			l = l.Set(launcherFlags.Flag(a[:i]), a[i+1:])
			continue
		}
		if seen[a] {
			continue
		}
		seen[a] = true
		l = l.Set(launcherFlags.Flag(a))
	}
	controlURL, err := l.Launch()
	if err != nil {
		return nil, err
	}
	b := rod.New().ControlURL(controlURL)
	if err := b.Connect(); err != nil {
		return nil, err
	}
	return b, nil
}
func listFrames(page *rod.Page) []*rod.Page {
	var out []*rod.Page
	var walk func(*rod.Page)
	walk = func(p *rod.Page) {
		out = append(out, p)
		var n int
		if !evalJSON(p, `() => document.querySelectorAll('iframe').length`, &n) || n == 0 {
			return
		}
		els, err := p.Timeout(time.Second).Elements("iframe")
		if err != nil {
			return
		}
		for _, el := range els {
			if visible, err := el.Visible(); err != nil || !visible {
				continue
			}
			if fr, ok := safeFrame(el); ok {
				walk(fr)
			}
		}
	}
	walk(page)
	return out
}
func ListFrames(page *rod.Page) []*rod.Page { return listFrames(page) }
func safeFrame(el *rod.Element) (fr *rod.Page, ok bool) {
	defer func() {
		if recover() != nil {
			fr, ok = nil, false
		}
	}()
	fr, err := el.Frame()
	if err != nil || fr == nil {
		return nil, false
	}
	return fr, true
}
func evalJSON(p *rod.Page, js string, out interface{}, args ...interface{}) bool {
	res, err := safeEval(p, 15*time.Second, js, args...)
	if err != nil || res == nil {
		return false
	}
	return res.Value.Unmarshal(out) == nil
}
func EvalJSON(p *rod.Page, js string, out interface{}, args ...interface{}) bool {
	return evalJSON(p, js, out, args...)
}
func safeEval(p *rod.Page, timeout time.Duration, js string, args ...interface{}) (res *proto.RuntimeRemoteObject, err error) {
	defer func() {
		if r := recover(); r != nil {
			res, err = nil, errf("页面已失效: %v", r)
		}
	}()
	if p == nil {
		return nil, errf("页面为空")
	}
	return p.Timeout(timeout).Eval(js, args...)
}
func SafeEval(p *rod.Page, timeout time.Duration, js string, args ...interface{}) (*proto.RuntimeRemoteObject, error) {
	return safeEval(p, timeout, js, args...)
}
func safeElementEval(el *rod.Element, js string) (res *proto.RuntimeRemoteObject, err error) {
	defer func() {
		if r := recover(); r != nil {
			res, err = nil, errf("元素已失效: %v", r)
		}
	}()
	if el == nil {
		return nil, errf("元素为空")
	}
	return el.Eval(js)
}
func SafeElementEval(el *rod.Element, js string) (*proto.RuntimeRemoteObject, error) {
	return safeElementEval(el, js)
}
func SafeElementScreenshot(el *rod.Element, format proto.PageCaptureScreenshotFormat, quality int) (bin []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			bin, err = nil, errf("元素截图时页面已失效: %v", r)
		}
	}()
	if el == nil {
		return nil, errf("截图元素为空")
	}
	return el.Screenshot(format, quality)
}
func SaveVerificationFailureScreenshot(page *rod.Page, statusPath string) (path string, err error) {
	defer func() {
		if r := recover(); r != nil {
			path, err = "", errf("验证页面截图失败: %v", r)
		}
	}()
	if page == nil || statusPath == "" {
		return "", errf("验证页面或状态路径为空")
	}
	bin, err := page.Timeout(8*time.Second).Screenshot(false, &proto.PageCaptureScreenshot{Format: proto.PageCaptureScreenshotFormatPng})
	if err != nil {
		return "", err
	}
	if len(bin) == 0 {
		return "", errf("验证页面截图为空")
	}
	path = filepath.Join(filepath.Dir(statusPath), "verification-error.png")
	if err := os.WriteFile(path, bin, 0o600); err != nil {
		return "", err
	}
	return path, nil
}
func evalText(p *rod.Page, js string) string {
	var s string
	if evalJSON(p, js, &s) {
		return s
	}
	return ""
}
func EvalText(p *rod.Page, js string) string { return evalText(p, js) }
func currentURL(p *rod.Page) string {
	if u := evalText(p, `() => location.href`); u != "" {
		return u
	}
	if info, err := p.Info(); err == nil && info != nil {
		return info.URL
	}
	return ""
}
func CurrentURL(p *rod.Page) string { return currentURL(p) }
func frameText(p *rod.Page) string {
	return evalText(p, `() => (document.body && document.body.innerText) || ''`)
}
func FrameText(p *rod.Page) string { return frameText(p) }
func videoIDFromURL(platform, raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i, part := range parts {
		part = strings.ToLower(part)
		if platform == "wechat" && host == "channels.weixin.qq.com" && part == "post" || platform == "douyin" && (host == "douyin.com" || strings.HasSuffix(host, ".douyin.com")) && (part == "video" || part == "post") {
			if i+1 < len(parts) {
				next := strings.ToLower(parts[i+1])
				if next == "list" || next == "edit" {
					continue
				}
				if next != "detail" && validVideoID(parts[i+1]) {
					return parts[i+1]
				}
			}
			for _, key := range []string{"video_id", "aweme_id", "id"} {
				if id := u.Query().Get(key); validVideoID(id) {
					return id
				}
			}
		}
	}
	return ""
}
func VideoIDFromURL(platform, raw string) string { return videoIDFromURL(platform, raw) }

var videoIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func validVideoID(id string) bool { return videoIDPattern.MatchString(id) }
func ValidVideoID(id string) bool { return validVideoID(id) }
func resolveURL(base, ref string) string {
	if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") || strings.HasPrefix(ref, "data:") {
		return ref
	}
	bu, err := url.Parse(base)
	if err != nil {
		return ref
	}
	ru, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return bu.ResolveReference(ru).String()
}
func ResolveURL(base, ref string) string { return resolveURL(base, ref) }
