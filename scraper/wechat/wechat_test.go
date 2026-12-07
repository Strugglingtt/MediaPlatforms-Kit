package wechat

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Strugglingtt/MediaPlatforms-Kit/scraper"
	"github.com/go-rod/rod/lib/proto"
)

func TestParseWechatAccountExternalID(t *testing.T) {
	account := parseWechatAccount("视频号 · 助手\n测试号\n视频号 Id：sph_12345\n关注者 100")
	if account.Name == nil || *account.Name != "测试号" || account.ExternalID == nil || *account.ExternalID != "sph_12345" || account.SphID == nil || *account.SphID != "sph_12345" {
		t.Fatalf("unexpected account: %+v", account)
	}
}

func TestWechatPlatformLoggedIn(t *testing.T) {
	for _, test := range []struct {
		url  string
		want bool
	}{
		{"https://channels.weixin.qq.com/platform", true},
		{"https://channels.weixin.qq.com/platform/post/list", true},
		{"https://channels.weixin.qq.com/login.html?redirect=/platform", false},
		{"https://other.example.com/platform", false},
	} {
		if got := wechatPlatformLoggedIn(test.url); got != test.want {
			t.Errorf("wechatPlatformLoggedIn(%q) = %v, want %v", test.url, got, test.want)
		}
	}
}

func TestConfigAndInvalidCookie(t *testing.T) {
	dir := t.TempDir()
	cookie := filepath.Join(dir, "invalid.json")
	if err := os.WriteFile(cookie, []byte("not json"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := scraper.Config{CookiePath: cookie, ProfileDir: filepath.Join(dir, "profile"), QRPath: filepath.Join(dir, "qr.png"), StatusPath: filepath.Join(dir, "status.json"), Headless: true}
	c := New(cfg).(*client)
	login := c.options(true)
	if login.CookiePath != cfg.CookiePath || login.ProfileDir != cfg.ProfileDir || login.QRPath != cfg.QRPath || login.StatusPath != cfg.StatusPath || !login.Headless || !login.NoWaitScan || !login.LoginOnly {
		t.Fatalf("login options: %+v", login)
	}
	if opts := c.options(false); opts.LoginOnly || !opts.NoWaitScan {
		t.Fatalf("scrape options: %+v", opts)
	}
	if opts := New(scraper.Config{WaitForScan: true}).(*client).options(true); opts.NoWaitScan {
		t.Fatalf("blocking login options: %+v", opts)
	}
	if _, err := c.Login(); err == nil {
		t.Fatal("invalid injected cookie should fail before launching browser")
	}
	if _, err := c.Scrape(); err == nil {
		t.Fatal("invalid injected cookie should fail before launching browser")
	}
}

func TestWechatMediaURLAcceptsHTTP(t *testing.T) {
	for _, tt := range []struct{ input, want string }{
		{"https://video.example.com/watch.mp4?token=abc", "https://video.example.com/watch.mp4?token=abc"},
		{"http://video.example.com/watch.mp4", "http://video.example.com/watch.mp4"},
		{"blob:https://channels.weixin.qq.com/abc", ""},
		{"", ""},
	} {
		if got := wechatMediaURL(tt.input); got != tt.want {
			t.Errorf("wechatMediaURL(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestWechatVideoListReadyChecksPageContent(t *testing.T) {
	chrome := scraper.FindChrome()
	if chrome == "" {
		t.Skip("Chrome not installed")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `<html><body>视频号主页 <a href="/platform/post/list">视频管理</a></body></html>`)
	}))
	defer server.Close()
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true, Bin: chrome})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	if err := page.Navigate(server.URL + "/platform/post/list"); err != nil {
		t.Fatal(err)
	}
	if wechatVideoListReady(page) {
		t.Fatal("homepage content at the list URL must not count as a loaded video list")
	}
	if _, err := page.Eval(`() => { document.body.innerHTML = '<div class="post-feed-item">Video</div>' }`); err != nil {
		t.Fatal(err)
	}
	if !wechatVideoListReady(page) {
		t.Fatal("video card should mark the list as loaded")
	}
	if _, err := page.Eval(`() => {
  document.body.innerHTML = '<div id="list-root"></div>';
  document.querySelector('#list-root').attachShadow({mode: 'open'}).innerHTML =
    '<div data-video-id="WX_video_123"><img src="data:image/png;base64,iVBORw0KGgo=" />' +
    '<div>2026年10月14日 18:30</div><div>193 2 3 4 5</div>' +
    '<a href="https://channels.weixin.qq.com/platform/post/WX_video_123">查看</a>' +
    '<video src="https://video.example.com/WX_video_123.mp4?token=abc"></video></div>';
}`); err != nil {
		t.Fatal(err)
	}
	if !wechatVideoListReady(page) {
		t.Fatal("thumbnail list in shadow DOM should be recognized")
	}
	items := extractWechatItems(page)
	if len(items) != 1 || items[0].VideoID != "WX_video_123" || items[0].Views != "193" || items[0].VideoURL != "https://video.example.com/WX_video_123.mp4?token=abc" {
		t.Fatalf("shadow DOM video extraction failed: %+v", items)
	}
	if _, err := page.Eval(`() => {
  const root = document.querySelector('#list-root').shadowRoot;
  root.innerHTML = '<div data-video-id="WX_video_456"><div><img src="data:image/png;base64,iVBORw0KGgo=" />' +
    '<div>2026年10月14日 18:30</div><div>197 0 0 1 0</div></div></div>';
}`); err != nil {
		t.Fatal(err)
	}
	items = extractWechatItems(page)
	if len(items) != 1 || items[0].VideoID != "WX_video_456" || items[0].Views != "197" || items[0].VideoURL != "" {
		t.Fatalf("video ID on card ancestor was not extracted: %+v", items)
	}
	if _, err := page.Eval(`() => {
  const root = document.querySelector('#list-root').shadowRoot;
  root.querySelector('[data-video-id]').innerHTML += '<video><source src="http://video.example.com/other.mp4"></video>';
}`); err != nil {
		t.Fatal(err)
	}
	items = extractWechatItems(page)
	if len(items) != 1 || items[0].VideoURL != "http://video.example.com/other.mp4" {
		t.Fatalf("video source URL was not extracted: %+v", items)
	}
	if _, err := page.Eval(`() => {
  const root = document.querySelector('#list-root').shadowRoot;
  root.querySelector('video').remove();
  root.querySelector('[data-video-id]').innerHTML +=
    '<a href="https://channels.weixin.qq.com/platform/post/WX_video_456">查看</a>' +
    '<video src="blob:https://channels.weixin.qq.com/fake"></video>';
}`); err != nil {
		t.Fatal(err)
	}
	items = extractWechatItems(page)
	if len(items) != 1 || items[0].VideoURL != "" {
		t.Fatalf("post link or blob URL must not become video URL: %+v", items)
	}
	if _, err := page.Eval(`() => {
  const root = document.querySelector('#list-root').shadowRoot;
  root.innerHTML = [
    '<div data-video-id="first"><img src="data:image/png;base64,iVBORw0KGgo=" /><div>2026年10月14日 18:30</div><video src="https://video.example.com/first.mp4"></video></div>',
    '<div data-video-id="second"><img src="data:image/png;base64,iVBORw0KGgo=" /><div>2026年10月14日 18:29</div><video src="https://video.example.com/second.mp4"></video></div>'
  ].join('');
}`); err != nil {
		t.Fatal(err)
	}
	items = extractWechatItems(page)
	if len(items) != 2 || items[0].VideoID != "first" || items[0].VideoURL != "https://video.example.com/first.mp4" ||
		items[1].VideoID != "second" || items[1].VideoURL != "https://video.example.com/second.mp4" {
		t.Fatalf("video URLs were not kept with their own list rows: %+v", items)
	}
}

func TestWechatPreviewURLsMatchClickedRows(t *testing.T) {
	chrome := scraper.FindChrome()
	if chrome == "" {
		t.Skip("Chrome not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true, Bin: chrome})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	if err := page.Navigate("about:blank"); err != nil {
		t.Fatal(err)
	}
	if _, err := page.Eval(`() => {
  document.body.innerHTML = [
    '<div class="post-feed-item" data-video-id="first"><img src="data:image/png;base64,iVBORw0KGgo="></div>',
    '<div class="post-feed-item" data-video-id="second"><img src="data:image/png;base64,iVBORw0KGgo="></div>'
  ].join('');
  document.querySelectorAll('.post-feed-item').forEach((row, index) => {
    row.querySelector('img').onclick = () => {
      const modal = document.createElement('div');
      modal.className = 'media-full-screen-wrap';
      modal.innerHTML = '<button class="close">×</button><video id="fullScreenVideo" src="https://video.example.com/' +
        (index ? 'second' : 'first') + '.mp4"></video>';
      modal.querySelector('button').onclick = () => modal.remove();
      document.body.appendChild(modal);
    };
  });
}`); err != nil {
		t.Fatal(err)
	}
	for index, want := range []string{"https://video.example.com/first.mp4", "https://video.example.com/second.mp4"} {
		got, err := wechatPreviewURL(page, page, index, []string{"first", "second"}[index])
		if err != nil || got != want {
			t.Fatalf("row %d preview URL = %q, err %v, want %q", index, got, err, want)
		}
		if wechatPreviewPresent(page) {
			t.Fatalf("row %d preview remains open", index)
		}
	}
	if got, err := wechatPreviewURL(page, page, 0, "second"); err == nil || got != "" {
		t.Fatalf("mismatched row must not return another video's URL: got %q, err %v", got, err)
	}
}

func TestWechatPreviewClosesButtonOutsideModal(t *testing.T) {
	chrome := scraper.FindChrome()
	if chrome == "" {
		t.Skip("Chrome not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true, Bin: chrome})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	if err := page.Navigate("about:blank"); err != nil {
		t.Fatal(err)
	}
	if _, err := page.Eval(`() => {
  document.body.innerHTML = '<div class="post-feed-item" data-video-id="first">' +
    '<img src="data:image/png;base64,iVBORw0KGgo="></div>';
  document.querySelector('img').onclick = () => {
    const overlay = document.createElement('div');
    overlay.innerHTML = '<button class="close" aria-label="关闭">×</button>' +
      '<div class="media-full-screen-wrap"><video id="fullScreenVideo" ' +
      'src="https://video.example.com/first.mp4"></video></div>';
    overlay.querySelector('button').onclick = () => overlay.remove();
    document.body.appendChild(overlay);
  };
}`); err != nil {
		t.Fatal(err)
	}
	got, err := wechatPreviewURL(page, page, 0, "first")
	if err != nil || got != "https://video.example.com/first.mp4" {
		t.Fatalf("preview URL = %q, err %v", got, err)
	}
	if wechatPreviewPresent(page) {
		t.Fatal("preview remained open after clicking outer close button")
	}
}
