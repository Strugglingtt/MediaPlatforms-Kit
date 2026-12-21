package wechat

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Strugglingtt/MediaPlatforms-Kit/scraper"
	"github.com/go-rod/rod/lib/proto"
)

// 用本地页面复现保存的助手页面结构，覆盖标签切换、同名会话和发送回执。
func TestGreetingInbox(t *testing.T) {
	if scraper.FindChrome() == "" {
		t.Skip("本机未安装 Chrome")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true, UserDataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	closeBrowser := scraper.CloseBrowserOnCancel(browser, nil)
	defer closeBrowser()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = page.Eval(`() => {
	  const host = document.createElement('wujie-app');
	  host.dataset.wujieId = 'interaction';
	  document.body.append(host);
	  const root = host.attachShadow({mode:'open'});
	  root.innerHTML = '<div class="body-wrap"><div class="private-msg-list"><div class="private-msg-list-header">' +
	    '<li class="weui-desktop-tab__nav weui-desktop-tab__nav_current"><a>私信</a></li>' +
	    '<li class="weui-desktop-tab__nav"><a>打招呼消息</a></li></div><div class="private-msg-wrapper"></div></div>' +
	    '<div class="session-dialog"><div class="header"><h2 class="left"><span>客户</span></h2></div>' +
	    '<div class="session-content-wrapper"><div class="content-left"></div></div>' +
	    '<div class="footer"><textarea class="edit_area"></textarea><div class="weui-desktop-btn_wrp default btn"><button type="button">发送</button></div></div></div></div>';
	  const rows = root.querySelector('.private-msg-wrapper');
	  const row = '<div class="session-wrap"><div class="avatar"><i class="dot"></i></div><div class="feed-title"><span class="name">客户</span></div></div>';
	  rows.innerHTML = row;
	  const tabs = root.querySelectorAll('li');
	  tabs[1].querySelector('a').onclick = () => {
	    tabs[0].classList.remove('weui-desktop-tab__nav_current');
	    tabs[1].classList.add('weui-desktop-tab__nav_current');
	    rows.innerHTML = row + row;
	    for (const item of rows.children) item.onclick = () => {
	      rows.querySelector('.active-session')?.classList.remove('active-session');
	      item.classList.add('active-session');
	      item.querySelector('.dot')?.remove();
	    };
	  };
	  window.sends = 0;
	  root.querySelector('button').onclick = () => {
	    window.sends++;
	    const wrapper = document.createElement('div');
	    wrapper.className = 'text-wrapper';
	    wrapper.innerHTML = '<div class="content-right"></div>';
	    root.querySelector('.session-content-wrapper').append(wrapper);
	    wrapper.__vue__ = {record:{message:{textMsg:{content:root.querySelector('textarea').value}}}};
	    window.outgoing = wrapper;
	  };
	}`)
	if err != nil {
		t.Fatal(err)
	}
	check := func(action string, token uint, want string) {
		t.Helper()
		scriptAction := action
		if action != "probe" && !strings.Contains(action, "_") {
			scriptAction = "greeting_" + action
		}
		res, err := page.Eval(greetingScript, scriptAction, token, "您好", "[]")
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Value.Get("state").Str(); got != want {
			t.Fatalf("%s: got %s, want %s", action, got, want)
		}
	}
	check("select", 1, "inactive")
	check("select", 2, "selected")
	check("submit", 1, "changed")
	check("submit", 2, "submitted")
	check("confirm", 2, "waiting")
	_, err = page.Eval(`() => {window.outgoing.querySelector('.content-right').innerHTML='<i class="fail-icon"></i>'}`)
	if err != nil {
		t.Fatal(err)
	}
	check("confirm", 2, "failed")
	_, err = page.Eval(`() => window.outgoing.querySelector('.fail-icon').remove()`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = page.Eval(`() => {window.outgoing.__vue__.record.message.svrMsgId='confirmed'}`)
	if err != nil {
		t.Fatal(err)
	}
	confirmedGreeting, err := page.Eval(greetingScript, "greeting_confirm", 2, "您好", "[]")
	if err != nil || confirmedGreeting.Value.Get("state").Str() != "sent" ||
		confirmedGreeting.Value.Get("incomingSignature").Str() != `[]` {
		t.Fatalf("greeting confirmation baseline: %v, %v", confirmedGreeting, err)
	}
	check("submit", 2, "replied")
	check("select", 3, "selected")
	check("submit", 2, "changed")
	_, err = page.Eval(`() => {
		window.outgoing.remove();
		document.querySelector('wujie-app').shadowRoot.querySelector('textarea').value = '草稿';
	}`)
	if err != nil {
		t.Fatal(err)
	}
	check("submit", 3, "draft")
	check("select", 4, "selected")
	_, err = page.Eval(`() => {
	  const root = document.querySelector('wujie-app').shadowRoot;
	  const tabs = root.querySelectorAll('.private-msg-list-header li');
	  tabs[1].classList.remove('weui-desktop-tab__nav_current');
	  tabs[0].classList.add('weui-desktop-tab__nav_current');
	  const rows = root.querySelector('.private-msg-wrapper');
	  rows.innerHTML = '<div class="session-wrap"><div class="avatar"><i class="dot"></i></div><div class="feed-title"><span class="name">客户</span></div></div>';
	  const row = rows.firstElementChild;
	  row.onclick = () => { row.classList.add('active-session'); row.querySelector('.dot')?.remove(); };
	  root.querySelector('.session-content-wrapper').innerHTML = '<div class="content-left"><div class="bubble"><pre class="message-plain">hhhh</pre></div><div class="profile left-profile">早上好55286 男 广东 深圳简介：nothing here</div></div>';
	}`)
	if err != nil {
		t.Fatal(err)
	}
	privateSelect, err := page.Eval(greetingScript, "private_select", 5, "", `["[\"客户\",\"\"]"]`)
	if err != nil || privateSelect.Value.Get("state").Str() != "selected" {
		t.Fatalf("private select: %v, %v", privateSelect, err)
	}
	privateBaseline, err := page.Eval(greetingScript, "private_capture", 5, "", "[]")
	if err != nil || privateBaseline.Value.Get("state").Str() != "observed" || privateBaseline.Value.Get("lastText").Str() != "hhhh" {
		t.Fatalf("private baseline: %v, %v", privateBaseline, err)
	}
	privateWaiting, err := page.Eval(greetingScript, "private_capture", 5, "", "[]")
	if err != nil || privateWaiting.Value.Get("state").Str() != "observed" ||
		privateWaiting.Value.Get("incomingSignature").Str() != privateBaseline.Value.Get("incomingSignature").Str() {
		t.Fatalf("private unchanged capture: %v, %v", privateWaiting, err)
	}
	_, err = page.Eval(`() => {
	  const root = document.querySelector('wujie-app').shadowRoot;
	  root.querySelector('.left-profile').textContent = '早上好55286 男 广东 深圳简介：profile changed';
	}`)
	if err != nil {
		t.Fatal(err)
	}
	profileChanged, err := page.Eval(greetingScript, "private_capture", 5, "", "[]")
	if err != nil || profileChanged.Value.Get("state").Str() != "observed" ||
		profileChanged.Value.Get("lastText").Str() != "hhhh" ||
		profileChanged.Value.Get("incomingSignature").Str() != privateBaseline.Value.Get("incomingSignature").Str() {
		t.Fatalf("profile change must not alter the incoming message: %v, %v", profileChanged, err)
	}
	_, err = page.Eval(`() => {
		const root = document.querySelector('wujie-app').shadowRoot;
		const message = document.createElement('div');
		message.className = 'content-left';
		message.innerHTML = '<div class="bubble"><pre class="message-plain">再次消息</pre></div>';
		root.querySelector('.session-content-wrapper').append(message);
	}`)
	if err != nil {
		t.Fatal(err)
	}
	privateCapture, err := page.Eval(greetingScript, "private_capture", 5, "", "[]")
	if err != nil || privateCapture.Value.Get("state").Str() != "observed" || privateCapture.Value.Get("lastText").Str() != "再次消息" {
		t.Fatalf("private capture: %v, %v", privateCapture, err)
	}
	_, err = page.Eval(`() => {
		const root = document.querySelector('wujie-app').shadowRoot;
		const message = document.createElement('div');
		message.className = 'content-right';
		message.textContent = '机器人回复';
		root.querySelector('.session-content-wrapper').append(message);
	}`)
	if err != nil {
		t.Fatal(err)
	}
	privateOutgoing, err := page.Eval(greetingScript, "private_capture", 5, "", "[]")
	if err != nil || privateOutgoing.Value.Get("state").Str() != "observed" ||
		privateOutgoing.Value.Get("incomingSignature").Str() != privateCapture.Value.Get("incomingSignature").Str() {
		t.Fatalf("private outgoing capture: %v, %v", privateOutgoing, err)
	}
	_, err = page.Eval(`() => {
	  const root = document.querySelector('wujie-app').shadowRoot;
	  const rows = root.querySelector('.private-msg-wrapper');
	  rows.innerHTML = '<div class="session-wrap"><div class="avatar"></div><div class="feed-title"><span class="name">客户甲</span></div></div>' +
	    '<div class="session-wrap"><div class="avatar"></div><div class="feed-title"><span class="name">客户乙</span></div></div>';
	  for (const row of rows.children) row.onclick = () => {
	    rows.querySelector('.active-session')?.classList.remove('active-session');
	    row.classList.add('active-session');
	    root.querySelector('.session-dialog .header h2.left span').textContent = row.querySelector('.name').textContent;
	  };
	}`)
	if err != nil {
		t.Fatal(err)
	}
	for cursor, want := range []string{"客户甲", "客户乙"} {
		selected, selectErr := page.Eval(greetingScript, "private_select", 20+cursor, "", "[]", cursor)
		if selectErr != nil || selected.Value.Get("state").Str() != "selected" || selected.Value.Get("name").Str() != want {
			t.Fatalf("private round-robin cursor %d: %v, %v", cursor, selected, selectErr)
		}
	}
	_, err = page.Eval(`() => {
	  const root = document.querySelector('wujie-app').shadowRoot;
	  const tabs = root.querySelectorAll('.private-msg-list-header li');
	  tabs[0].classList.remove('weui-desktop-tab__nav_current');
	  tabs[1].classList.add('weui-desktop-tab__nav_current');
	  root.querySelector('.private-msg-wrapper').innerHTML =
	    '<div class="session-wrap"><div class="avatar"></div><div class="feed-title"><span class="name">无红点客户</span></div></div>';
	}`)
	if err != nil {
		t.Fatal(err)
	}
	greetingSelect, err := page.Eval(greetingScript, "greeting_select", 6, "您好", "[]")
	if err != nil || greetingSelect.Value.Get("state").Str() != "selected" {
		t.Fatalf("greeting select without unread dot: %v, %v", greetingSelect, err)
	}
	count, err := page.Eval(`() => window.sends`)
	if err != nil || count.Value.Int() != 1 {
		t.Fatalf("发送次数异常: %v, %v", count, err)
	}
}

func TestImportSessionUsesFreshProfileWithoutDeletingOldProfile(t *testing.T) {
	baseDir := t.TempDir()
	profileDir := filepath.Join(baseDir, "profile")
	if err := os.MkdirAll(profileDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profileDir, "old-state"), []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}

	client, err := NewGreetingClient(GreetingOptions{BaseDir: baseDir})
	if err != nil {
		t.Fatal(err)
	}
	state := `{"cookies":[{"name":"session","value":"latest","domain":"channels.weixin.qq.com","path":"/","expires":0,"httpOnly":true,"secure":true,"sameSite":"Lax"}],"origins":[{"origin":"https://channels.weixin.qq.com","localStorage":[{"name":"token","value":"latest"}]}]}`
	if err := client.ImportSession(context.Background(), []byte(state)); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(filepath.Join(baseDir, "cookies.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != state {
		t.Fatalf("saved session mismatch: %s", got)
	}
	if _, err := os.Stat(filepath.Join(profileDir, "old-state")); err != nil {
		t.Fatalf("old browser profile was modified: %v", err)
	}
	if client.profileDir == profileDir || !strings.HasPrefix(client.profileDir, filepath.Join(baseDir, "profile-")) {
		t.Fatalf("unexpected new profile directory: %s", client.profileDir)
	}
	firstProfile := client.profileDir
	if err := client.ImportSession(context.Background(), []byte(state)); err != nil {
		t.Fatal(err)
	}
	if client.profileDir != firstProfile {
		t.Fatalf("retry changed profile directory: %s, want %s", client.profileDir, firstProfile)
	}
}
