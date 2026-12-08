package scraper

import (
	"bytes"
	"fmt"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod/lib/proto"
)

func TestSaveVerificationFailureScreenshot(t *testing.T) {
	if FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := LaunchBrowser(BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape("<div style='height:3000px'><h2>身份验证</h2></div>")); err != nil {
		t.Fatal(err)
	}
	if err := page.Timeout(3 * time.Second).WaitLoad(); err != nil {
		t.Fatal(err)
	}
	path, err := SaveVerificationFailureScreenshot(page, filepath.Join(t.TempDir(), "status.json"))
	if err != nil {
		t.Fatal(err)
	}
	bin, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(bin, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatal("verification screenshot is not a PNG")
	}
	image, err := png.DecodeConfig(bytes.NewReader(bin))
	if err != nil || image.Height >= 3000 {
		t.Fatalf("expected viewport screenshot, size=%dx%d, err=%v", image.Width, image.Height, err)
	}
}

func TestSelectSMSVerification(t *testing.T) {
	if FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := LaunchBrowser(BrowserOptions{Headless: true})
	if err != nil {
		t.Fatalf("launch browser: %v", err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	load := func(html string) {
		t.Helper()
		if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
			t.Fatal(err)
		}
		if err := page.Timeout(3 * time.Second).WaitLoad(); err != nil {
			t.Fatal(err)
		}
		if _, err := page.Timeout(3 * time.Second).Eval(`() => document.readyState === 'complete'`); err != nil {
			t.Fatal(err)
		}
	}
	choice := `<main id="choice"><h2>身份验证</h2><section><div onclick="window.face=(window.face||0)+1">手机刷脸验证</div><div id="receive" onclick="window.attempts=(window.attempts||0)+1; if(window.advance) setTimeout(()=>document.getElementById('choice').innerHTML='<p>验证码已发送至 138****1234</p><input placeholder=短信验证码>', 200)"><span><span>接收短信验证码</span></span></div><div onclick="window.send=(window.send||0)+1">发送短信验证</div></section></main>`
	load(`<button onclick="window.chosen='login'">接收短信验证码</button>`)
	if SelectSMSVerification(page) {
		t.Fatal("clicked on initial login page")
	}
	load(`<h2>身份验证</h2><div onclick="window.chosen='send'">发送短信验证</div>`)
	if SelectSMSVerification(page) {
		t.Fatal("clicked without the SMS reception option")
	}
	load(choice)
	if selected, reason := SelectSMSVerificationState(page); selected || !strings.Contains(reason, `"trusted":true`) || !strings.Contains(reason, `"choice":true`) {
		t.Fatalf("unchanged choice was reported selected: %v, %q", selected, reason)
	}
	if got := EvalText(page, `() => JSON.stringify([window.attempts,window.face||0,window.send||0])`); got != `[2,0,0]` {
		t.Fatalf("wrong option or duplicate click: %s", got)
	}
	if _, err := page.Eval(`() => {window.advance = true}`); err != nil {
		t.Fatal(err)
	}
	if selected, reason := SelectSMSVerificationState(page); !selected {
		t.Fatalf("async choice did not advance: %s", reason)
	}
	if got := EvalText(page, `() => JSON.stringify([window.attempts,window.face||0,window.send||0])`); got != `[3,0,0]` {
		t.Fatalf("retry clicked wrong option: %s", got)
	}
	if SelectSMSVerification(page) {
		t.Fatal("clicked on code entry page")
	}
	load(choice)
	if _, err := page.Eval(`() => {window.advance = true}`); err != nil {
		t.Fatal(err)
	}
	if !SelectSMSVerification(page) {
		t.Fatal("did not select choice on a new page")
	}
	load(`<h2>身份验证</h2><div id="host"></div>`)
	if _, err := page.Eval(`() => { const root = document.getElementById('host').attachShadow({mode:'open'}); root.innerHTML = '<div>手机刷脸验证</div><div onclick="this.getRootNode().host.outerHTML=\'<p>验证码已发送至 138****1234</p><input placeholder=短信验证码>\'"><span>接收短信验证码</span></div><div onclick="window.send=true">发送短信验证</div>'; }`); err != nil {
		t.Fatal(err)
	}
	if selected, reason := SelectSMSVerificationState(page); !selected {
		t.Fatalf("shadow choice did not advance: %s", reason)
	}
	if got := EvalText(page, `() => String(!!window.send)`); got != "false" {
		t.Fatal("shadow choice clicked the third option")
	}
	load(`<iframe srcdoc="<h2>身份验证</h2><div>手机刷脸验证</div><div onclick=&quot;parent.document.querySelector('iframe').style.display='none';parent.document.body.insertAdjacentHTML('beforeend','<p>验证码已发送至 138****1234</p><input placeholder=短信验证码>')&quot;><span>接收短信验证码</span></div><div>验证登录密码</div>"></iframe>`)
	frameElement, err := page.Timeout(3 * time.Second).Element("iframe")
	if err != nil {
		t.Fatal(err)
	}
	if err := frameElement.Timeout(3 * time.Second).WaitVisible(); err != nil {
		t.Fatal(err)
	}
	frame, err := frameElement.Frame()
	if err != nil {
		t.Fatal(err)
	}
	if err := frame.Timeout(3 * time.Second).WaitLoad(); err != nil {
		t.Fatal(err)
	}
	frameChoice, err := frame.Timeout(3 * time.Second).Element("h2")
	if err != nil {
		t.Fatal(err)
	}
	if err := frameChoice.Timeout(3 * time.Second).WaitVisible(); err != nil {
		t.Fatal(err)
	}
	if len(ListFrames(page)) != 2 || !SMSVerificationChoiceVisible(page) {
		t.Fatal("ready iframe choice was not found")
	}
	if selected, reason := SelectSMSVerificationState(page); !selected {
		t.Fatalf("iframe choice did not advance: %s", reason)
	}
	if visible, err := frameElement.Visible(); err != nil || visible || SMSVerificationChoiceVisible(page) {
		t.Fatalf("hidden iframe choice remained visible: iframe=%v err=%v", visible, err)
	}
}

func TestSelectSMSVerificationTwoOptionChoice(t *testing.T) {
	if FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := LaunchBrowser(BrowserOptions{Headless: true})
	if err != nil {
		t.Fatalf("launch browser: %v", err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	html := `<style>#choice{position:fixed;inset:0;background:white;padding:24px}.row{height:64px;cursor:pointer}</style><input placeholder="验证码" maxlength="5">` +
		`<main id="choice"><h2>身份验证</h2><p>为保障账号安全，请先完成身份验证，以确保为本人操作</p><p>用户2492680933083</p>` +
		`<section><div class="row" onclick="if(!event.isTrusted)return; window.receive=(window.receive||0)+1; document.getElementById('choice').innerHTML='<h2>身份验证</h2><p>验证码已发送至 138****1234</p><input placeholder=短信验证码 maxlength=6><button>确认验证</button>'"><span class="icon"></span><span>接收短信验证码</span><span>›</span></div>` +
		`<div class="row" onclick="window.send=(window.send||0)+1"><span class="icon"></span><span>发送短信验证</span><span>›</span></div></section></main>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
		t.Fatal(err)
	}
	if err := page.Timeout(3 * time.Second).WaitLoad(); err != nil {
		t.Fatal(err)
	}
	if DetectSMSVerificationChoice(page) == nil {
		t.Fatal("two-option verification page was not detected")
	}
	if v := DetectPhoneVerification(page, "douyin"); v != nil {
		t.Fatalf("covered background input was reported as SMS code: %+v", v)
	}
	if err := ApplyVerification(page, VerificationCommand{Action: "submit", Code: "12345"}); err == nil {
		t.Fatal("covered background code form accepted a verification command")
	}
	if selected, reason := SelectSMSVerificationState(page); !selected {
		t.Fatalf("SMS reception did not open the code page: %s", reason)
	}
	if got := EvalText(page, `() => JSON.stringify([window.receive||0,window.send||0])`); got != "[1,0]" {
		t.Fatalf("wrong verification option clicked: %s", got)
	}
	if v := DetectPhoneVerification(page, "douyin"); v == nil || v.Step != "code" || v.CodeLength != 6 {
		t.Fatalf("code page was not detected: %+v", v)
	}
}

func TestSelectSMSVerificationCreatorCenterFallback(t *testing.T) {
	if FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := LaunchBrowser(BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	html := `<h2>身份验证</h2><div class="uc_verification_component_list_item-abc" onclick="document.querySelector('#panel').innerHTML='<h2>短信已发送至 181******60</h2><input placeholder=请输入验证码 maxlength=6>'">接收短信验证码</div>` +
		`<div class="uc_verification_component_list_item-abc">发送短信验证</div><div id="panel"></div>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
		t.Fatal(err)
	}
	if selected, reason := SelectSMSVerificationState(page); !selected {
		t.Fatalf("creator center choice did not advance: %s", reason)
	}
	if verification := DetectPhoneVerification(page, "douyin"); verification == nil || verification.Method != "sms" || verification.CodeLength != 6 {
		t.Fatalf("creator center SMS input not detected: %+v", verification)
	}
}

func TestClickSelectedSMSOptionFallbackOnlyTargetsReception(t *testing.T) {
	if FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := LaunchBrowser(BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	html := `<h2>身份验证</h2><div class="uc_verification_component_list_item-abc" data-mpk-sms-choice onclick="window.reception=(window.reception||0)+1">接收短信验证码</div>` +
		`<div class="uc_verification_component_list_item-abc" onclick="window.other=(window.other||0)+1">发送短信验证</div>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
		t.Fatal(err)
	}
	var clicked bool
	if !EvalJSON(page, clickSelectedSMSOptionJS, &clicked) || !clicked {
		t.Fatal("reception option was not clicked")
	}
	if got := EvalText(page, `() => JSON.stringify([window.reception||0,window.other||0])`); got != "[1,0]" {
		t.Fatalf("wrong option clicked: %s", got)
	}
	if _, err := page.Eval(`() => { const row = document.querySelector('[data-mpk-sms-choice]'); row.removeAttribute('data-mpk-sms-choice'); row.nextElementSibling.setAttribute('data-mpk-sms-choice', ''); }`); err != nil {
		t.Fatal(err)
	}
	if !EvalJSON(page, clickSelectedSMSOptionJS, &clicked) || clicked {
		t.Fatal("fallback clicked an option other than SMS reception")
	}
}

func TestSelectSMSVerificationClicksLabelAfterRowMiss(t *testing.T) {
	if FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := LaunchBrowser(BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	html := `<h2>身份验证</h2><div>手机刷脸验证</div>` +
		`<div style="width:350px;height:64px;padding:10px"><span style="display:inline-block;width:130px" onclick="window.labelClicked=true;document.body.innerHTML='<h2>身份验证</h2><p>验证码已发送至 138****1234</p><input placeholder=短信验证码>'">接收短信验证码</span></div>` +
		`<div>发送短信验证</div>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
		t.Fatal(err)
	}
	if err := page.Timeout(3 * time.Second).WaitLoad(); err != nil {
		t.Fatal(err)
	}
	if selected, reason := SelectSMSVerificationState(page); !selected {
		t.Fatalf("SMS label was not clicked after row miss: %s", reason)
	}
	if got := EvalText(page, `() => String(!!window.labelClicked)`); got != "true" {
		t.Fatalf("label click was not dispatched: %s", got)
	}
}

func TestSelectSMSVerificationClicksArrowAfterRowAndLabelMiss(t *testing.T) {
	if FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := LaunchBrowser(BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	html := `<h2>身份验证</h2><div>手机刷脸验证</div>` +
		`<div style="width:350px;height:64px;display:flex;align-items:center;justify-content:space-between">` +
		`<span>接收短信验证码</span><span style="width:30px;height:30px" onclick="window.arrowClicked=true;document.body.innerHTML='<h2>身份验证</h2><p>验证码已发送至 138****1234</p><input placeholder=短信验证码>'">›</span></div>` +
		`<div onclick="window.otherClicked=true">发送短信验证</div>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
		t.Fatal(err)
	}
	if err := page.Timeout(3 * time.Second).WaitLoad(); err != nil {
		t.Fatal(err)
	}
	if selected, reason := SelectSMSVerificationState(page); !selected {
		t.Fatalf("SMS arrow was not clicked after row and label miss: %s", reason)
	}
	if got := EvalText(page, `() => JSON.stringify([!!window.arrowClicked,!!window.otherClicked])`); got != "[true,false]" {
		t.Fatalf("wrong verification option clicked: %s", got)
	}
}

func TestSelectSMSVerificationCreatorCenterRow(t *testing.T) {
	if FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := LaunchBrowser(BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	html := `<div id="uc-second-verify"><article><div>身份验证</div><div class="list-AKRdS7">` +
		`<div class="uc_verification_component_list_item-ZI1VMT" onclick="window.face=true"><div>手机刷脸验证</div></div>` +
		`<div class="uc_verification_component_list_item-ZI1VMT" onclick="window.sms=true;document.querySelector('#uc-second-verify').innerHTML='<h2>身份验证</h2><p>验证码已发送至 138****1234</p><input placeholder=短信验证码>'"><div class="prefix-GMikj4">□</div><div class="content-ugDhRS"><div class="uc_verification_component_typography-IDQpSA">接收短信验证码</div></div><div><svg width="12" height="12"></svg></div></div>` +
		`<div class="uc_verification_component_list_item-ZI1VMT" onclick="window.password=true"><div>验证登录密码</div></div></div></article></div>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
		t.Fatal(err)
	}
	if err := page.Timeout(3 * time.Second).WaitLoad(); err != nil {
		t.Fatal(err)
	}
	if selected, reason := SelectSMSVerificationState(page); !selected {
		t.Fatalf("creator center SMS row was not selected: %s", reason)
	}
	if got := EvalText(page, `() => JSON.stringify([!!window.sms,!!window.face,!!window.password])`); got != "[true,false,false]" {
		t.Fatalf("wrong creator center row clicked: %s", got)
	}
}

func TestDetectPhoneVerificationIgnoresCoveredInput(t *testing.T) {
	if FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := LaunchBrowser(BrowserOptions{Headless: true})
	if err != nil {
		t.Fatalf("launch browser: %v", err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	html := `<h2>身份验证</h2><input placeholder="验证码" maxlength="5"><div style="position:fixed;inset:0;background:white">正在选择验证方式</div>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
		t.Fatal(err)
	}
	if err := page.Timeout(3 * time.Second).WaitLoad(); err != nil {
		t.Fatal(err)
	}
	if v := DetectPhoneVerification(page, "douyin"); v != nil {
		t.Fatalf("covered code input was reported as visible: %+v", v)
	}
	html = `<h2>身份验证</h2><iframe style="display:none" srcdoc="<h2>身份验证</h2><input placeholder='验证码' maxlength='5'>"></iframe>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
		t.Fatal(err)
	}
	if err := page.Timeout(3 * time.Second).WaitLoad(); err != nil {
		t.Fatal(err)
	}
	if frames := ListFrames(page); len(frames) != 1 {
		t.Fatalf("hidden verification iframe was traversed: %d frames", len(frames))
	}
	if v := DetectPhoneVerification(page, "douyin"); v != nil {
		t.Fatalf("hidden iframe code input was reported as visible: %+v", v)
	}
}

func TestSelectSMSVerificationAlternateCopy(t *testing.T) {
	if FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := LaunchBrowser(BrowserOptions{Headless: true})
	if err != nil {
		t.Fatalf("launch browser: %v", err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ title, face, sms string }{
		{"双重校验", "手机刷脸验证", "接收验证码"},
		{"安全验证", "刷脸验证", "接收短信验证码"},
		{"二次验证", "手机刷脸验证", "短信验证码验证"},
		{"双重校验", "验证登录密码", "接收验证码"},
	} {
		t.Run(tc.title+tc.sms, func(t *testing.T) {
			html := `<main id="choice"><h2>` + tc.title + `</h2><div onclick="window.face=true">` + tc.face + `</div><div onclick="this.closest('main').outerHTML='<h2>身份验证</h2><p>验证码已发送至 138****1234</p><input placeholder=短信验证码>'"><span>` + tc.sms + `</span></div></main>`
			if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
				t.Fatal(err)
			}
			if err := page.Timeout(3 * time.Second).WaitLoad(); err != nil {
				t.Fatal(err)
			}
			if DetectSMSVerificationChoice(page) == nil {
				t.Fatal("verification choice was not detected")
			}
			if selected, reason := SelectSMSVerificationState(page); !selected {
				t.Fatalf("SMS option did not advance: %s", reason)
			}
			if got := EvalText(page, `() => String(!!window.face)`); got != "false" {
				t.Fatal("face verification was selected")
			}
		})
	}
}

func TestSMSChoiceScreenshotLayout(t *testing.T) {
	if FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := LaunchBrowser(BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	for _, third := range []string{"验证登录密码", "发送短信验证"} {
		t.Run(third, func(t *testing.T) {
			// The option labels are nested differently, as on the identity-verification dialog.
			html := `<main id="choice"><header><h2>身份验证</h2></header><section class="options">` +
				`<div class="row" onclick="window.face=(window.face||0)+1"><span><b>手机刷脸验证</b></span></div>` +
				`<div class="row" onclick="window.sms=(window.sms||0)+1; if(window.advance) document.getElementById('choice').outerHTML='<h2>身份验证</h2><p>验证码已发送至 138****1234</p><input placeholder=短信验证码>'"><div><span>接收短信验证码</span></div></div>` +
				`<div class="row" onclick="window.third=(window.third||0)+1"><span>` + third + `</span></div></section></main>`
			load := func() {
				t.Helper()
				if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
					t.Fatal(err)
				}
				if _, err := page.Timeout(3 * time.Second).Eval(`() => document.readyState === 'complete' && document.querySelector('#choice .options') !== null`); err != nil {
					t.Fatal(err)
				}
			}
			load()
			if DetectSMSVerificationChoice(page) == nil {
				t.Fatal("visible choice was not detected")
			}
			if selected, reason := SelectSMSVerificationState(page); selected || reason == "" {
				t.Fatalf("choice did not advance but reported success: %v %q", selected, reason)
			}
			if got := EvalText(page, `() => JSON.stringify([window.sms||0,window.face||0,window.third||0])`); got != "[2,0,0]" {
				t.Fatalf("clicked wrong row: %s", got)
			}
			if _, err := page.Eval(`() => { window.advance = true }`); err != nil {
				t.Fatal(err)
			}
			if selected, reason := SelectSMSVerificationState(page); !selected {
				t.Fatalf("choice did not advance: %s", reason)
			}
			if got := EvalText(page, `() => JSON.stringify([window.sms||0,window.face||0,window.third||0])`); got != "[3,0,0]" {
				t.Fatalf("clicked wrong row on retry: %s", got)
			}
			load()
			if _, err := page.Eval(`() => { document.querySelector('h2').style.display='none' }`); err != nil {
				t.Fatal(err)
			}
			if SMSVerificationChoiceVisible(page) || SelectSMSVerification(page) {
				t.Fatal("hidden title was treated as a choice")
			}
			load()
			if _, err := page.Eval(`() => { document.querySelectorAll('.row')[1].style.opacity='0' }`); err != nil {
				t.Fatal(err)
			}
			if SMSVerificationChoiceVisible(page) || SelectSMSVerification(page) {
				t.Fatal("hidden SMS row was treated as a choice")
			}
		})
	}
}

func TestVerificationFlow(t *testing.T) {
	p := NewPendingLogin("qr", "", "waiting")
	choice := &LoginVerification{Method: "choice", Step: "select_sms", Action: "select_sms"}
	p.SetVerification(choice)
	cmd := VerificationCommand{VerificationID: choice.ID, Action: "select_sms"}
	if p.SubmitVerification(VerificationCommand{VerificationID: "stale", Action: "select_sms"}) || p.SubmitVerification(VerificationCommand{VerificationID: choice.ID, Action: "send"}) || !p.SubmitVerification(cmd) || p.SubmitVerification(cmd) {
		t.Fatal("choice command validation failed")
	}
	<-p.VerificationCommands()
	p.CompleteVerification(cmd, nil)
	p.SetVerification(choice)
	if p.SubmitVerification(cmd) {
		t.Fatal("choice was clicked twice")
	}
	sms := &LoginVerification{Method: "sms", Step: "send", CanResend: true, PhoneMasked: "138****1234"}
	p.SetVerification(sms)
	if sms.ID == choice.ID {
		t.Fatal("old choice ID remained valid")
	}
	if p.SubmitVerification(cmd) {
		t.Fatal("old choice command accepted")
	}
	cmd = VerificationCommand{VerificationID: sms.ID, Action: "send"}
	if !p.SubmitVerification(cmd) || p.SubmitVerification(cmd) {
		t.Fatal("send deduplication failed")
	}
	<-p.VerificationCommands()
	p.CompleteVerification(cmd, Errf("页面切换"))
	if !p.SubmitVerification(cmd) {
		t.Fatal("failed page operation was not retryable")
	}
	<-p.VerificationCommands()
	p.CompleteVerification(cmd, nil)
	if !p.verificationSentAt.IsZero() || p.Status("douyin", false).Verification.CanResend || p.SubmitVerification(cmd) {
		t.Fatal("button click was treated as SMS delivery or repeated")
	}
	code := &LoginVerification{Method: "sms", Step: "code", CanSubmit: true, CodeLength: 6}
	p.SetVerification(code)
	if p.verificationSentAt.IsZero() || p.verificationSendPending {
		t.Fatal("code page did not confirm SMS send")
	}
	st := p.Status("douyin", false)
	st.Verification.Step = "tampered"
	if p.Status("douyin", false).Verification.Step != "code" {
		t.Fatal("status leaked mutable verification")
	}
	if st.Verification.RetryAfterSeconds < 1 || p.SubmitVerification(VerificationCommand{VerificationID: sms.ID, Action: "resend"}) {
		t.Fatal("cooldown not enforced")
	}
	cmd = VerificationCommand{VerificationID: sms.ID, Action: "submit", Code: "123456"}
	if !p.SubmitVerification(cmd) {
		t.Fatal("valid code rejected")
	}
	<-p.VerificationCommands()
	p.CompleteVerification(cmd, nil)
	if p.SubmitVerification(cmd) {
		t.Fatal("duplicate submit accepted")
	}
	errorPage := &LoginVerification{Method: "sms", Step: "error", CanSubmit: true, CanResend: true, CodeLength: 6}
	p.SetVerification(errorPage)
	if p.Status("douyin", false).Verification.Step != "error" || p.verificationErrors != 1 {
		t.Fatal("page error was not counted once")
	}
	p.SetVerification(errorPage)
	if p.verificationErrors != 1 {
		t.Fatal("polling the same error page counted twice")
	}
	for i := 2; i <= 5; i++ {
		if !p.SubmitVerification(cmd) {
			t.Fatalf("attempt %d rejected", i)
		}
		<-p.VerificationCommands()
		p.CompleteVerification(cmd, Errf("浏览器接口异常"))
		if p.verificationErrors != i-1 || !p.SubmitVerification(cmd) {
			t.Fatalf("browser error changed the count or blocked retry: %d", p.verificationErrors)
		}
		<-p.VerificationCommands()
		p.CompleteVerification(cmd, nil)
		p.SetVerification(errorPage)
		p.SetVerification(errorPage)
		if p.verificationErrors != i {
			t.Fatalf("failure count after retry %d: %d", i, p.verificationErrors)
		}
	}
	if p.Status("douyin", false).Verification.Step != "locked" || p.SubmitVerification(cmd) {
		t.Fatalf("lockout not enforced: errors=%d status=%#v", p.verificationErrors, p.Status("douyin", false).Verification)
	}
	p.verificationSentAt = time.Now().Add(-time.Minute)
	resend := VerificationCommand{VerificationID: sms.ID, Action: "resend"}
	if !p.SubmitVerification(resend) {
		t.Fatal("resend rejected after cooldown")
	}
	<-p.VerificationCommands()
	p.CompleteVerification(resend, nil)
	if p.verificationErrors != 5 || !p.verificationSendPending {
		t.Fatal("resend click cleared lockout before page confirmation")
	}
	p.SetVerification(code)
	if p.Status("douyin", false).Verification.Step != "code" {
		t.Fatal("resend did not clear lockout")
	}
	p.verificationSentAt = time.Now().Add(-6 * time.Minute)
	p.SetVerification(&LoginVerification{Method: "sms", Step: "code", CanResend: true, CodeLength: 6})
	if p.Status("douyin", false).Verification.Step != "expired" || p.SubmitVerification(cmd) {
		t.Fatal("expired code accepted")
	}
	if !p.SubmitVerification(resend) {
		t.Fatal("expired code cannot be resent")
	}
}

func TestInitialVerificationGapCreatesSessionID(t *testing.T) {
	p := NewPendingLogin("qr", "", "waiting")
	p.SetVerification(nil)
	choice := &LoginVerification{Method: "choice", Step: "select_sms", Action: "select_sms"}
	p.SetVerification(choice)
	if choice.ID == "" || p.Status("douyin", false).Verification.ID != choice.ID {
		t.Fatal("initial page gap left the verification ID empty")
	}
	cmd := VerificationCommand{VerificationID: choice.ID, Action: "select_sms"}
	if !p.SubmitVerification(cmd) {
		t.Fatal("SMS choice could not be submitted after an initial page gap")
	}
	<-p.VerificationCommands()
	p.CompleteVerification(cmd, nil)
	p.SetVerification(nil)
	p.SetVerification(choice)
	if p.Status("douyin", false).Verification.ID != choice.ID {
		t.Fatal("transient gap changed the existing verification ID")
	}
}

func TestVerificationTransientGapAndAutomaticSend(t *testing.T) {
	p := NewPendingLogin("qr", "", "waiting")
	p.SetVerification(&LoginVerification{Method: "sms", Step: "code", CanSubmit: true, CanResend: true, CodeLength: 6})
	id := p.Status("douyin", false).Verification.ID
	p.verificationSentAt = time.Now().Add(-time.Minute)
	p.verificationErrors = 3
	p.SetVerification(nil)
	if p.verification == nil || !p.verificationGap || p.verificationErrors != 3 || p.verificationSentAt.IsZero() {
		t.Fatal("transient page gap reset verification state")
	}
	if st := p.Status("douyin", false); st.Verification != nil || st.Stage != LoginStageVerification || st.Waiting || st.QRImage != "" {
		t.Fatalf("blank page exposed a new scan or stale verification: %#v", st)
	}
	if p.SubmitVerification(VerificationCommand{VerificationID: id, Action: "submit", Code: "123456"}) {
		t.Fatal("blank page allowed submission")
	}
	p.SetVerification(&LoginVerification{Method: "sms", Step: "error", CanSubmit: true, CanResend: true, CodeLength: 6})
	if p.verificationErrors != 3 || p.Status("douyin", false).Verification.ID != id {
		t.Fatalf("gap recovery changed verification session: errors=%d", p.verificationErrors)
	}
	p.SetVerification(nil)
	p.SetVerification(&LoginVerification{Method: "sms", Step: "error", CanSubmit: true, CanResend: true, CodeLength: 6})
	if p.verificationErrors != 3 {
		t.Fatalf("repeated page detection changed the count: %d", p.verificationErrors)
	}
	q := NewPendingLogin("qr", "", "waiting")
	q.SetVerification(&LoginVerification{Method: "sms", Step: "code", CanSubmit: true, CodeLength: 6})
	if q.verificationSentAt.IsZero() || q.Status("douyin", false).Verification.RetryAfterSeconds == 0 {
		t.Fatal("automatic-send code page did not initialize its cooldown")
	}
}

func TestVerificationGapReturnsToScanOnlyAfterNewQR(t *testing.T) {
	p := NewPendingLogin("old-qr", "", "waiting")
	p.SetVerification(&LoginVerification{Method: "sms", Step: "code", CanSubmit: true, CodeLength: 6})
	p.SetVerification(nil)
	if st := p.Status("douyin", false); st.Stage != LoginStageVerification || st.QRImage != "" {
		t.Fatalf("page transition exposed the old login QR: %#v", st)
	}
	p.UpdateQR("new-qr", "")
	if st := p.Status("douyin", false); st.Stage != LoginStageWaiting || st.QRImage != "new-qr" || st.Verification != nil {
		t.Fatalf("new login QR did not restore scan state: %#v", st)
	}
}

func TestPendingVerificationWithoutDetectedMethodDoesNotRequestRescan(t *testing.T) {
	p := NewPendingLogin("", "", "身份验证中，请完成验证")
	p.SetStage(LoginStageVerification, "")
	p.SetVerification(nil)
	if st := p.Status("douyin", false); st.Stage != LoginStageVerification || st.Waiting || st.Verification != nil {
		t.Fatalf("undetected verification page requested a new scan: %#v", st)
	}
}

func TestVerificationRetryUsesPageCountdown(t *testing.T) {
	p := NewPendingLogin("qr", "", "waiting")
	p.SetVerification(&LoginVerification{Method: "sms", Step: "code", CanSubmit: true, CanResend: true, CodeLength: 6, RetryAfterSeconds: 47})
	p.verificationSentAt = time.Now().Add(-30 * time.Second)
	v := *p.Status("douyin", false).Verification
	if v.RetryAfterSeconds != 47 || v.CanResend {
		t.Fatalf("page countdown was not preserved: retry=%d can_resend=%v", v.RetryAfterSeconds, v.CanResend)
	}
	p.verificationSentAt = time.Now().Add(-55 * time.Second)
	p.SetVerification(&LoginVerification{Method: "sms", Step: "code", CanSubmit: true, RetryAfterSeconds: 17})
	v = *p.Status("douyin", false).Verification
	if v.RetryAfterSeconds != 17 || v.CanResend {
		t.Fatalf("page countdown did not advance with elapsed time: retry=%d can_resend=%v", v.RetryAfterSeconds, v.CanResend)
	}
	p.SetVerification(&LoginVerification{Method: "sms", Step: "code", CanSubmit: true, CanResend: true})
	v = *p.Status("douyin", false).Verification
	if v.RetryAfterSeconds != 0 || !v.CanResend {
		t.Fatalf("enabled platform resend control was blocked by fallback timer: retry=%d can_resend=%v", v.RetryAfterSeconds, v.CanResend)
	}
}

func TestMaskedPhoneIsDisplayOnly(t *testing.T) {
	cases := []struct {
		phone string
		want  string
	}{
		{"139*******25", "139*******25"},
		{"138***12", "138***12"},
		{"138********1234", "138********1234"},
		{"138****1234", "138****1234"},
		{"138**1234", ""},
		{"138*********12", ""},
		{"138***1", ""},
		{"138***12345", ""},
		{"13812345678", ""},
	}
	for _, tc := range cases {
		t.Run(tc.phone, func(t *testing.T) {
			p := NewPendingLogin("qr", "", "waiting")
			p.SetVerification(&LoginVerification{Method: "sms", Step: "send", PhoneMasked: tc.phone, CanResend: true})
			if got := p.Status("douyin", false).Verification.PhoneMasked; got != tc.want {
				t.Fatalf("masked display phone = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDetectPhoneVerificationMaskedPhone(t *testing.T) {
	if FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := LaunchBrowser(BrowserOptions{Headless: true})
	if err != nil {
		t.Fatalf("launch browser: %v", err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, html, step, phone string
		found                   bool
	}{
		{"masked send", `<p>139*******25</p><button>发送验证码</button>`, "send", "139*******25", true},
		{"masked code", `<p>验证码已发送至 138********1234</p><input placeholder="短信验证码">`, "code", "138********1234", true},
		{"legacy mask", `<p>138****1234</p><button>发送验证码</button>`, "send", "138****1234", true},
		{"plain phone", `<p>13812345678</p><button>发送验证码</button>`, "", "", false},
		{"too many stars", `<p>139*********25</p><button>发送验证码</button>`, "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(tc.html)); err != nil {
				t.Fatal(err)
			}
			if err := page.WaitLoad(); err != nil {
				t.Fatal(err)
			}
			got := DetectPhoneVerification(page, "douyin")
			if !tc.found {
				if got != nil {
					t.Fatalf("unexpected verification: %#v", got)
				}
				return
			}
			if got == nil || got.Method != "sms" || got.Step != tc.step || got.PhoneMasked != tc.phone {
				t.Fatalf("verification = %#v, want step %q phone %q", got, tc.step, tc.phone)
			}
		})
	}
}

func TestPhoneVerificationSendAndResendDOM(t *testing.T) {
	if FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := LaunchBrowser(BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	load := func(html string) {
		t.Helper()
		if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
			t.Fatal(err)
		}
		if err := page.WaitLoad(); err != nil {
			t.Fatal(err)
		}
	}
	for _, label := range []string{"发送验证码", "获取验证码", "点击手机接收验证码", "重新发送验证码"} {
		t.Run(label, func(t *testing.T) {
			load(`<h2>身份验证</h2><input placeholder="短信验证码"><button id="send" onclick="window.clicked=(window.clicked||0)+1;this.innerText='60s后重新发送'">` + label + `</button><button id="submit" onclick="window.submitted=true">确认</button>`)
			v := DetectPhoneVerification(page, "douyin")
			if v == nil || v.Step != "code" || !v.CanResend || !v.CanSubmit {
				t.Fatalf("code page with send button: %#v", v)
			}
			if err := ApplyVerification(page, VerificationCommand{Action: "resend"}); err != nil {
				t.Fatal(err)
			}
			if got := EvalText(page, `() => JSON.stringify([window.clicked||0,!!window.submitted])`); got != `[1,false]` {
				t.Fatalf("wrong button clicked: %s", got)
			}
		})
	}
	load(`<h2>接收短信验证码</h2><p>短信已发送至 181******60</p><input placeholder="请输入验证码" maxlength="6"><div>52s后重新发送</div>`)
	if v := DetectPhoneVerification(page, "douyin"); v == nil || v.Step != "code" || v.RetryAfterSeconds != 52 || v.CanResend {
		t.Fatalf("page countdown not detected: %+v", v)
	}
	load(`<h2>身份验证</h2><input placeholder="短信验证码"><button onclick="window.send=true">发送验证码</button><button onclick="window.resend=true;this.innerText='60s后重新发送'">重新发送</button>`)
	if err := ApplyVerification(page, VerificationCommand{Action: "resend"}); err != nil {
		t.Fatal(err)
	}
	if got := EvalText(page, `() => JSON.stringify([!!window.send,!!window.resend])`); got != `[false,true]` {
		t.Fatalf("resend did not prefer explicit button: %s", got)
	}
	load(`<h2>身份验证</h2><button id="send" onclick="window.clicked=(window.clicked||0)+1">发送验证码</button>`)
	if v := DetectPhoneVerification(page, "douyin"); v == nil || v.Step != "send" || !v.CanResend || v.CanSubmit {
		t.Fatalf("send-only page: %#v", v)
	}
	if err := ApplyVerification(page, VerificationCommand{Action: "send"}); err != nil {
		t.Fatal(err)
	}
	if got := EvalText(page, `() => String(window.clicked||0)`); got != "1" {
		t.Fatalf("send button click count: %s", got)
	}
	load(`<h2>接收短信验证码</h2><p>短信已发送至 181******60</p><div class="input"><input placeholder="请输入验证码" maxlength="6"><div class="resend" onclick="window.resent=(window.resent||0)+1;this.innerText='60s后重新发送'">重新发送</div></div><div class="verify">验证</div>`)
	if v := DetectPhoneVerification(page, "douyin"); v == nil || v.Step != "code" || !v.CanResend || v.CodeLength != 6 {
		t.Fatalf("custom resend control not detected: %+v", v)
	}
	if err := ApplyVerification(page, VerificationCommand{Action: "resend"}); err != nil {
		t.Fatalf("custom resend control not clickable: %v", err)
	}
	if got := EvalText(page, `() => String(window.resent||0)`); got != "1" {
		t.Fatalf("custom resend click count = %s, want 1", got)
	}
	load(`<h2>身份验证</h2><input placeholder="短信验证码"><button disabled onclick="window.clicked=true">发送验证码</button><button aria-disabled="true" onclick="window.clicked=true">重新发送</button><button onclick="window.submitted=true">确认</button>`)
	if v := DetectPhoneVerification(page, "douyin"); v == nil || v.Step != "code" || v.CanResend {
		t.Fatalf("disabled buttons offered resend: %#v", v)
	}
	if err := ApplyVerification(page, VerificationCommand{Action: "resend"}); err == nil {
		t.Fatal("disabled send button was clicked")
	}
	load(`<h2>身份验证</h2><input placeholder="短信验证码"><button onclick="window.submitted=true">确认</button>`)
	if v := DetectPhoneVerification(page, "douyin"); v == nil || v.CanResend {
		t.Fatalf("page without send button offered resend: %#v", v)
	}
	if err := ApplyVerification(page, VerificationCommand{Action: "resend"}); err == nil {
		t.Fatal("resend succeeded without a send button")
	}
	if err := ApplyVerification(page, VerificationCommand{Action: "submit", Code: "123456"}); err != nil {
		t.Fatalf("submit regressed: %v", err)
	}
	if got := EvalText(page, `() => JSON.stringify([document.querySelector('input').value,!!window.submitted])`); got != `["123456",true]` {
		t.Fatalf("submit did not fill and click: %s", got)
	}
}

func TestApplyVerificationResendRequiresPageAck(t *testing.T) {
	if FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := LaunchBrowser(BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	html := `<h2>接收短信验证码</h2><p>短信已发送至 181******60</p><input placeholder="请输入验证码"><div onclick="window.clicked=true">重新发送</div>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
		t.Fatal(err)
	}
	if err := page.Timeout(3 * time.Second).WaitLoad(); err != nil {
		t.Fatal(err)
	}
	err = ApplyVerification(page, VerificationCommand{Action: "resend"})
	if err == nil || !strings.Contains(err.Error(), "没有出现新的发送倒计时") {
		t.Fatalf("resend without page acknowledgement returned %v", err)
	}
	if got := EvalText(page, `() => String(window.clicked||false)`); got != "true" {
		t.Fatalf("real resend control was not clicked: %s", got)
	}
}

func TestApplyVerificationCustomDouyinButton(t *testing.T) {
	if FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := LaunchBrowser(BrowserOptions{Headless: true})
	if err != nil {
		t.Fatalf("launch browser: %v", err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	html := `<main><h2>身份验证</h2><p>短信已发送至 181******60</p><div class="code-input"><input placeholder="请输入验证码" maxlength="6"></div><div class="verify" onclick="window.clickedCode=document.querySelector('input').value">验证</div></main>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
		t.Fatal(err)
	}
	if err := page.Timeout(3 * time.Second).WaitLoad(); err != nil {
		t.Fatal(err)
	}
	if v := DetectPhoneVerification(page, "douyin"); v == nil || v.Step != "code" || v.CodeLength != 6 {
		t.Fatalf("SMS code page not detected: %+v", v)
	}
	if err := ApplyVerification(page, VerificationCommand{Action: "submit", Code: "123456"}); err != nil {
		t.Fatalf("custom Verify button not found: %v", err)
	}
	if got := EvalText(page, `() => window.clickedCode||''`); got != "123456" {
		t.Fatalf("custom button did not receive the code before clicking: %q", got)
	}
}

func TestApplyVerificationCreatorSMSUsesPageClick(t *testing.T) {
	if FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := LaunchBrowser(BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	html := `<main class="second_verify_panel"><h2>身份验证</h2><input placeholder="请输入验证码" maxlength="6" oninput="document.querySelector('button').disabled=true;setTimeout(()=>{document.querySelector('button').disabled=false},40)"><button onclick="window.clicked={trusted:event.isTrusted,value:document.querySelector('input').value}">验证</button></main>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
		t.Fatal(err)
	}
	if err := page.Timeout(3 * time.Second).WaitLoad(); err != nil {
		t.Fatal(err)
	}
	if err := ApplyVerification(page, VerificationCommand{Action: "submit", Code: "123456"}); err != nil {
		t.Fatal(err)
	}
	var clicked struct {
		Trusted bool   `json:"trusted"`
		Value   string `json:"value"`
	}
	if !EvalJSON(page, `() => window.clicked`, &clicked) || clicked.Trusted || clicked.Value != "123456" {
		t.Fatalf("creator SMS button did not receive a DOM click: %+v", clicked)
	}
}

func TestPendingLoginResendLifecycle(t *testing.T) {
	withoutButton := NewPendingLogin("qr", "", "waiting")
	withoutButton.SetVerification(&LoginVerification{Method: "sms", Step: "send", CanResend: true})
	withoutButton.SetVerification(&LoginVerification{Method: "sms", Step: "code", CanSubmit: true})
	missing := VerificationCommand{VerificationID: withoutButton.Status("douyin", false).Verification.ID, Action: "resend"}
	withoutButton.verificationSentAt = time.Now().Add(-61 * time.Second)
	if withoutButton.Status("douyin", false).Verification.CanResend || withoutButton.SubmitVerification(missing) {
		t.Fatal("code page without send button offered resend")
	}
	withoutButton.verificationErrors = 5
	if v := withoutButton.Status("douyin", false).Verification; v.Step != "locked" || v.CanResend || withoutButton.SubmitVerification(missing) {
		t.Fatalf("locked page without send button offered resend: %#v", v)
	}

	p := NewPendingLogin("qr", "", "waiting")
	p.SetVerification(&LoginVerification{Method: "sms", Step: "send", CanResend: true})
	id := p.Status("douyin", false).Verification.ID
	send := VerificationCommand{VerificationID: id, Action: "send"}
	resend := VerificationCommand{VerificationID: id, Action: "resend"}
	if !p.SubmitVerification(send) || p.SubmitVerification(send) {
		t.Fatal("send was not deduplicated")
	}
	<-p.VerificationCommands()
	p.CompleteVerification(send, nil)
	if p.Status("douyin", false).Verification.CanResend || p.SubmitVerification(send) {
		t.Fatal("send repeated while awaiting page confirmation")
	}
	code := &LoginVerification{Method: "sms", Step: "code", CanSubmit: true, CodeLength: 6}
	p.SetVerification(code)
	if v := p.Status("douyin", false).Verification; v.Step != "code" || v.CanResend || v.RetryAfterSeconds == 0 || p.SubmitVerification(resend) {
		t.Fatalf("cooldown not enforced: %#v", v)
	}
	p.verificationSentAt = time.Now().Add(-61 * time.Second)
	p.SetVerification(&LoginVerification{Method: "sms", Step: "code", CanSubmit: true, CanResend: true, CodeLength: 6})
	if v := p.Status("douyin", false).Verification; !v.CanResend || v.RetryAfterSeconds != 0 || !p.SubmitVerification(resend) || p.SubmitVerification(resend) {
		t.Fatalf("resend after cooldown failed: %#v", v)
	}
	<-p.VerificationCommands()
	p.CompleteVerification(resend, nil)
	if p.Status("douyin", false).Verification.CanResend || p.SubmitVerification(resend) {
		t.Fatal("resend repeated before code page confirmation")
	}
	p.SetVerification(code)
	if v := p.Status("douyin", false).Verification; v.RetryAfterSeconds == 0 || v.CanResend {
		t.Fatalf("resend did not restart cooldown: %#v", v)
	}
	p.verificationSentAt = time.Now().Add(-6 * time.Minute)
	p.SetVerification(&LoginVerification{Method: "sms", Step: "code", CanResend: true, CodeLength: 6})
	if v := p.Status("douyin", false).Verification; v.Step != "expired" || v.CanSubmit || !v.CanResend || !p.SubmitVerification(resend) {
		t.Fatalf("expired code cannot be resent: %#v", v)
	}
	<-p.VerificationCommands()
	p.CompleteVerification(resend, nil)
	p.SetVerification(code)
	if v := p.Status("douyin", false).Verification; v.Step != "code" || v.RetryAfterSeconds == 0 {
		t.Fatalf("expired resend not confirmed: %#v", v)
	}
	p.verificationErrors = 5
	p.verificationSentAt = time.Now().Add(-61 * time.Second)
	p.SetVerification(&LoginVerification{Method: "sms", Step: "code", CanResend: true, CodeLength: 6})
	if v := p.Status("douyin", false).Verification; v.Step != "locked" || v.CanSubmit || !v.CanResend || !p.SubmitVerification(resend) {
		t.Fatalf("locked code cannot be resent: %#v", v)
	}
	<-p.VerificationCommands()
	p.CompleteVerification(resend, nil)
	if p.SubmitVerification(resend) {
		t.Fatal("locked resend clicked twice before confirmation")
	}
	p.SetVerification(code)
	if v := p.Status("douyin", false).Verification; v.Step != "code" || v.CanResend || p.verificationErrors != 0 {
		t.Fatalf("locked resend did not reset after confirmation: %#v", v)
	}
}

func ExamplePendingLogin_SubmitVerification() {
	// This example simulates page observations; it does not send or receive a real SMS.
	p := NewPendingLogin("qr", "", "waiting")
	choice := &LoginVerification{Method: "choice", Step: "select_sms", Action: "select_sms"}
	p.SetVerification(choice)
	fmt.Println("second option:", p.Status("demo", false).Verification.Action)
	cmd := VerificationCommand{VerificationID: choice.ID, Action: "select_sms"}
	fmt.Println("select:", p.SubmitVerification(cmd))
	fmt.Println("page command:", (<-p.VerificationCommands()).Action)
	p.CompleteVerification(cmd, nil)

	// The simulated page now offers an explicit send button.
	sms := &LoginVerification{Method: "sms", Step: "send", CanResend: true, PhoneMasked: "138****1234"}
	p.SetVerification(sms)
	cmd = VerificationCommand{VerificationID: sms.ID, Action: "send"}
	fmt.Println("send:", p.SubmitVerification(cmd))
	fmt.Println("page command:", (<-p.VerificationCommands()).Action)
	p.CompleteVerification(cmd, nil)
	fmt.Println("after click:", p.Status("demo", false).Verification.Step)

	// Only observing the code-entry page confirms the send in PendingLogin.
	p.SetVerification(&LoginVerification{Method: "sms", Step: "code", CanSubmit: true, CanResend: true, CodeLength: 6})
	fmt.Println("page:", p.Status("demo", false).Verification.Step)
	cmd = VerificationCommand{VerificationID: sms.ID, Action: "submit", Code: "123456"}
	fmt.Println("submit:", p.SubmitVerification(cmd))
	fmt.Println("page command:", (<-p.VerificationCommands()).Action)
	p.CompleteVerification(cmd, nil)

	// The simulated page rejects the first code, then accepts the retry.
	p.SetVerification(&LoginVerification{Method: "sms", Step: "error", CanSubmit: true, CanResend: true, CodeLength: 6})
	fmt.Println("page feedback:", p.Status("demo", false).Verification.Step)
	fmt.Println("retry:", p.SubmitVerification(cmd))
	fmt.Println("page command:", (<-p.VerificationCommands()).Action)
	p.CompleteVerification(cmd, nil)
	p.SetVerification(&LoginVerification{Method: "sms", Step: "code", CanSubmit: true, CodeLength: 6})
	fmt.Println("page feedback:", p.Status("demo", false).Verification.Step)
	p.SetOutcome(LoginStageDone, "simulated login succeeded")
	fmt.Println("login:", p.Status("demo", false).Stage)
	// Output:
	// second option: select_sms
	// select: true
	// page command: select_sms
	// send: true
	// page command: send
	// after click: send
	// page: code
	// submit: true
	// page command: submit
	// page feedback: error
	// retry: true
	// page command: submit
	// page feedback: submitted
	// login: done
}

func TestPendingLoginQRRefreshRequests(t *testing.T) {
	p := NewPendingLogin("old", "", "waiting")
	if !p.RequestQRRefresh() || p.RequestQRRefresh() {
		t.Fatal("refresh must accept only one outstanding request")
	}
	select {
	case <-p.QRRefreshRequests():
	default:
		t.Fatal("refresh request was not queued")
	}
	if p.RequestQRRefresh() {
		t.Fatal("in-flight refresh was accepted twice")
	}
	p.CompleteQRRefresh(Errf("not found"))
	if p.RequestQRRefresh() {
		t.Fatal("refresh accepted before previous result was read")
	}
	if err := <-p.QRRefreshResults(); err == nil || err.Error() != "not found" {
		t.Fatalf("unexpected refresh result: %v", err)
	}
	if p.Status("douyin", false).QRImage != "old" {
		t.Fatal("failed refresh replaced the old QR")
	}
	p.SetVerification(&LoginVerification{Method: "sms"})
	if p.RequestQRRefresh() {
		t.Fatal("refresh accepted during SMS verification")
	}
	p.SetVerification(&LoginVerification{Method: "qr", Step: "scan"})
	if !p.RequestQRRefresh() {
		t.Fatal("refresh rejected during QR verification scan")
	}
	<-p.QRRefreshRequests()
	p.CompleteQRRefresh(Errf("no refresh control"))
	if err := <-p.QRRefreshResults(); err == nil || err.Error() != "no refresh control" {
		t.Fatalf("QR verification refresh result = %v", err)
	}
	p.SetVerification(nil)
	if !p.RequestQRRefresh() {
		t.Fatal("refresh not accepted after returning to waiting")
	}
	<-p.QRRefreshRequests()
	p.CompleteQRRefresh(nil)
	<-p.QRRefreshResults()
	p.SetOutcome(LoginStageTimeout, "timeout")
	if p.RequestQRRefresh() {
		t.Fatal("refresh accepted after timeout")
	}
	p.Finish()
	if p.RequestQRRefresh() {
		t.Fatal("refresh accepted after finish")
	}
}

func TestPendingLoginVerificationStatusAndProtocol(t *testing.T) {
	p := NewPendingLogin("qr", "", "waiting")
	v := &LoginVerification{Method: "sms", Step: "send", CanResend: true, CanSubmit: true}
	p.SetVerification(v)
	status := p.Status("douyin", false)
	if status.Stage != LoginStageVerification || status.Verification == nil {
		t.Fatalf("verification status not exposed: %#v", status)
	}
	if len(v.ID) != 64 || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(v.ID) {
		t.Fatalf("verification ID is not a 256-bit hex token: %q", v.ID)
	}
	v.Step = "code"
	v.CanSubmit = true
	p.SetVerification(v)
	if !p.SubmitVerification(VerificationCommand{VerificationID: v.ID, Action: "resend"}) {
		t.Fatal("resend was rejected when sending is available")
	}
	<-p.VerificationCommands()
	p.CompleteVerification(VerificationCommand{VerificationID: v.ID, Action: "resend"}, nil)
	p.SetStage(LoginStageWaiting, "")
	if p.SubmitVerification(VerificationCommand{VerificationID: v.ID, Action: "resend"}) {
		t.Fatal("verification accepted outside verification stage")
	}
	p.SetStage(LoginStageVerification, "")
	p.verificationSentAt = time.Time{}
	v.Step = "submitted"
	v.CanSubmit = false
	p.SetVerification(v)
	status = p.Status("douyin", false)
	if status.Verification.Step != "submitted" || status.Verification.CanSubmit {
		t.Fatalf("submitted state was lost: %#v", status.Verification)
	}
	if !regexp.MustCompile(`^\d+$`).MatchString("123456") || regexp.MustCompile(`^\d+$`).MatchString("12a456") {
		t.Fatal("digit-only code protocol is incorrect")
	}
	if err := ApplyVerification(nil, VerificationCommand{Action: "submit", Code: "12ab"}); err == nil {
		t.Fatal("invalid code was accepted")
	}
}
