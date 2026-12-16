package wechat

import (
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
		res, err := page.Eval(greetingScript, action, token, "您好")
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
	check("confirm", 2, "sent")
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
	check("select", 4, "idle")
	count, err := page.Eval(`() => window.sends`)
	if err != nil || count.Value.Int() != 1 {
		t.Fatalf("发送次数异常: %v, %v", count, err)
	}
}
