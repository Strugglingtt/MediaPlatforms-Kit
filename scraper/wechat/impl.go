package wechat

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Strugglingtt/MediaPlatforms-Kit/scraper"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"
	"github.com/go-rod/rod/lib/proto"
)

type Result = scraper.Result
type Video = scraper.Video
type Account = scraper.Account
type PendingLogin = scraper.PendingLogin

const (
	LoginStageScanned = scraper.LoginStageScanned
	LoginStageTimeout = scraper.LoginStageTimeout
	wechatHomeURL     = "https://channels.weixin.qq.com/platform"
	wechatListURL     = "https://channels.weixin.qq.com/platform/post/list"
	wechatUA          = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36"
)

var (
	logInfo           = scraper.LogInfo
	logErr            = scraper.LogErr
	errF              = scraper.Errf
	urlParse          = scraper.UrlParse
	toInt             = scraper.ToInt
	normalizeTime     = scraper.NormalizeTime
	evalJSON          = scraper.EvalJSON
	listFrames        = scraper.ListFrames
	frameText         = scraper.FrameText
	currentURL        = scraper.CurrentURL
	validVideoID      = scraper.ValidVideoID
	videoIDFromURL    = scraper.VideoIDFromURL
	resolveURL        = scraper.ResolveURL
	safeEval          = scraper.SafeEval
	nowStr            = scraper.NowStr
	loginWaitDuration = scraper.LoginWaitDuration
	wechatBrowserArgs = []string{"no-sandbox", "disable-setuid-sandbox", "disable-dev-shm-usage", "disable-blink-features=AutomationControlled"}
	wechatNumRe       = regexp.MustCompile(`^\d+(?:\.\d+)?[万亿]?$`)
	wechatIDRe        = regexp.MustCompile(`(?i)视频号\s*ID\s*[:：]?\s*([A-Za-z0-9_\-]+)`)
	wechatFollowerRe  = regexp.MustCompile(`关注者\s*([\d.]+[万亿]?)`)
	wechatCountRe     = regexp.MustCompile(`视频\s*[（(]\s*(\d+)\s*[)）]`)
	dateRe            = regexp.MustCompile(`^(\d{4})年(\d{1,2})月(\d{1,2})日\s*(\d{1,2}):(\d{2})$`)
	wechatNonTitles   = map[string]bool{
		"发表视频": true, "视频管理": true, "特效创作工具": true, "合集": true,
		"置顶": true, "分享": true, "评论管理": true, "修改描述和封面": true,
		"可见权限": true, "删除": true, "全部视频": true,
	}
)

const wechatStealthJS = `
	Object.defineProperty(navigator, 'webdriver', { get: () => undefined });
`

const wechatRootsJS = `const roots = [document];
for (let i = 0; i < roots.length && i < 20; i++) {
  roots[i].querySelectorAll('*').forEach((el) => {
    if (el.shadowRoot && roots.length < 20) roots.push(el.shadowRoot);
  });
}`

const wechatRowsJS = wechatRootsJS + `
  const dateRe = /\d{4}年\d{1,2}月\d{1,2}日\s+\d{1,2}:\d{2}/;
  const rows = roots.flatMap((root) => [...root.querySelectorAll('div.post-feed-item')]);
  if (!rows.length) {
    const seen = new Set();
    roots.forEach((root) => {
      root.querySelectorAll('*').forEach((el) => {
        if (el.children.length || !dateRe.test((el.textContent || '').trim())) return;
        let row = el.parentElement;
        let candidate = null;
        for (let depth = 0; row && depth < 7; depth++, row = row.parentElement) {
          if (row.querySelector('img, canvas, [style*="background-image"]')) {
            candidate ||= row;
            if (row.querySelector('video')) { candidate = row; break; }
          }
        }
        if (candidate && !seen.has(candidate)) { seen.add(candidate); rows.push(candidate); }
      });
    });
  }`

const itemsJS = `() => {
  const out = [];
  ` + wechatRowsJS + `
  rows.forEach((it, rowIndex) => {
    const t = it.querySelector('.post-title, .post-desc, .post-description, [class*="post-title"], [class*="post-desc"]');
    const tm = it.querySelector('.time-label');
    const lines = (it.innerText || '').split(/\n+/).map(s => s.trim()).filter(Boolean);
    const timeIndex = lines.findIndex(s => dateRe.test(s));
    const fallbackTitle = lines.slice(0, timeIndex < 0 ? 0 : timeIndex).find(s =>
      s.length > 1 && s.length < 200 && !/^(?:\d{1,2}:\d{2}|\d+(?:\.\d+)?[万亿]?|编辑|修改描述和封面|置顶|分享|删除|可见权限|已发表)$/.test(s));
    const d = {};
    it.querySelectorAll('.post-data .data-item').forEach((row) => {
      const el = row.querySelector('.icon');
      if (!el) return;
      const cls = el.getAttribute('class') || '';
      let href = '';
      if (el.tagName && el.tagName.toLowerCase() === 'svg') {
        const u = el.querySelector('use');
        if (u) href = (u.getAttribute('xlink:href') || u.getAttribute('href') || '');
      }
      let key = '';
      if (cls.indexOf('eyes-on') >= 0) key = 'views';
      else if (cls.indexOf('like') >= 0) key = 'likes';
      else if (cls.indexOf('comment') >= 0) key = 'comments';
      else if (href.indexOf('share') >= 0) key = 'shares';
      else if (href.indexOf('thumb') >= 0) key = 'favorites';
      if (!key) return;
      const c = row.querySelector('.count');
      d[key] = c ? String(c.textContent).trim() : '0';
    });
    const metricText = timeIndex < 0 ? '' : lines.slice(timeIndex + 1).join(' ');
    const nums = metricText.match(/\d+(?:\.\d+)?[万亿]?/g) || [];
    ['views', 'likes', 'comments', 'shares', 'favorites'].forEach((key, index) => {
      if (!(key in d)) d[key] = nums[index] || '0';
    });
    const idSelector = '[data-video-id], [data-post-id], [data-export-id], [data-feed-id]';
    let idNode = it.matches(idSelector) ? it : it.querySelector(idSelector);
    if (!idNode) {
      let parent = it.parentElement;
      for (let depth = 0; parent && depth < 4; depth++, parent = parent.parentElement) {
        if (parent.matches(idSelector)) { idNode = parent; break; }
      }
    }
    const vueNode = [it, ...it.querySelectorAll('*')].find((el) => el.__vue__?.$props?.post || el.__vueParentComponent?.props?.post);
    const post = vueNode?.__vue__?.$props?.post || vueNode?.__vueParentComponent?.props?.post;
    const id = post?.exportId || post?.feedId || post?.videoId || post?.id ||
      (idNode && (idNode.getAttribute('data-video-id') || idNode.getAttribute('data-post-id') ||
      idNode.getAttribute('data-export-id') || idNode.getAttribute('data-feed-id'))) || '';
    const container = idNode && idNode.contains(it) ? idNode : it;
    const linkNodes = [...container.querySelectorAll('a[href]')];
    const mediaRoots = [container];
    for (let i = 0; i < mediaRoots.length && i < 20; i++) {
      mediaRoots[i].querySelectorAll('*').forEach((el) => {
        if (el.shadowRoot && mediaRoots.length < 20) mediaRoots.push(el.shadowRoot);
      });
    }
    const mediaURLs = mediaRoots.flatMap((root) => [...root.querySelectorAll('video')].flatMap((video) =>
      [video.currentSrc, video.src, video.getAttribute('src'),
       ...[...video.querySelectorAll('source')].map((source) => source.src || source.getAttribute('src'))]));
    const videoURL = mediaURLs.filter(Boolean).map((raw) => {
      try { return new URL(raw, location.href).href; } catch (_) { return ''; }
    }).find((url) => /^https?:\/\//i.test(url)) || '';
    out.push({
      row_index: rowIndex,
      video_id: typeof id === 'string' ? id.replace(/^export\//, '') : String(id),
      links: linkNodes.map(a => a.href),
      video_url: videoURL,
      title: (t ? String(t.textContent).trim() : '') || fallbackTitle || '',
      publish_time: tm ? String(tm.textContent).trim() : (timeIndex >= 0 ? lines[timeIndex].match(dateRe)?.[0] || '' : ''),
      stats: d,
    });
  });
  return out;
}`

const wechatListProbeJS = `() => {
  ` + wechatRootsJS + `
  const text = roots.map((root, i) => i ? root.textContent || '' : document.body?.innerText || '').join('\n');
  return {
    cards: roots.reduce((n, root) => n + root.querySelectorAll('div.post-feed-item').length, 0),
    images: roots.reduce((n, root) => n + root.querySelectorAll('img, canvas').length, 0),
    dates: (text.match(/\d{4}年\d{1,2}月\d{1,2}日/g) || []).length,
    shadow_roots: roots.length - 1,
    iframes: document.querySelectorAll('iframe').length,
    list_text: /全部视频|发表视频|暂无视频|暂无作品|视频\s*[（(]\s*\d+/.test(text),
    text: text.slice(0, 180),
  };
}`

type wechatListProbe struct {
	Cards       int    `json:"cards"`
	Images      int    `json:"images"`
	Dates       int    `json:"dates"`
	ShadowRoots int    `json:"shadow_roots"`
	Iframes     int    `json:"iframes"`
	ListText    bool   `json:"list_text"`
	Text        string `json:"text"`
}

func probeWechatList(page *rod.Page) (wechatListProbe, bool) {
	var probe wechatListProbe
	ok := wechatEvalJSON(page, 3*time.Second, wechatListProbeJS, &probe)
	return probe, ok
}

const wechatQRSrcJS = `() => {
  const img = document.querySelector('img.web_qrcode_img, img.js_qrcode_img');
  return img ? (img.getAttribute('src') || '') : '';
}`

const wechatScrollJS = `() => {
  const feed = document.querySelector('div.post-feed-item');
  let scroller = feed && feed.parentElement;
  while (scroller && scroller !== document.body && scroller !== document.documentElement) {
    if (scroller.scrollHeight > scroller.clientHeight + 50) break;
    scroller = scroller.parentElement;
  }
  scroller = scroller && scroller.scrollHeight > scroller.clientHeight + 50
    ? scroller : (document.scrollingElement || document.documentElement);
  try { scroller.scrollTop = scroller.scrollHeight; } catch (_) {}
  try { window.scrollTo(0, scroller.scrollHeight); } catch (_) {}
}`

type wechatRawItem struct {
	RowIndex    int
	VideoID     string
	VideoURL    string
	Title       string
	PublishTime string
	Views       string
	Likes       string
	Comments    string
	Shares      string
	Favorites   string
}

func parseWechatTextItems(text string) []wechatRawItem {
	var lines []string
	for _, ln := range strings.Split(text, "\n") {
		if s := strings.TrimSpace(ln); s != "" {
			lines = append(lines, s)
		}
	}
	items := []wechatRawItem{}
	for i, line := range lines {
		m := dateRe.FindStringSubmatch(line)
		if m == nil || i == 0 {
			continue
		}
		var nums []string
		for j := i + 1; j < len(lines) && len(nums) < 5 && wechatNumRe.MatchString(lines[j]); j++ {
			nums = append(nums, lines[j])
		}
		if len(nums) == 0 {
			continue
		}
		title := lines[i-1]
		if wechatNonTitles[title] {
			title = ""
		}
		pick := func(k int) string {
			if k < len(nums) {
				return nums[k]
			}
			return "0"
		}
		items = append(items, wechatRawItem{
			Title: title, PublishTime: normalizeTime(line), Views: pick(0), Likes: pick(1),
			Comments: pick(2), Shares: pick(3), Favorites: pick(4),
		})
	}
	return items
}

func extractWechatItems(scope *rod.Page) []wechatRawItem {
	items := []wechatRawItem{}
	var raw []struct {
		RowIndex    int               `json:"row_index"`
		VideoID     string            `json:"video_id"`
		VideoURL    string            `json:"video_url"`
		Links       []string          `json:"links"`
		Title       string            `json:"title"`
		PublishTime string            `json:"publish_time"`
		Stats       map[string]string `json:"stats"`
	}
	if !wechatEvalJSON(scope, 5*time.Second, itemsJS, &raw) {
		raw = nil
	}
	for _, r := range raw {
		title := strings.TrimSpace(r.Title)
		ptime := normalizeTime(r.PublishTime)
		if title == "" && ptime == "" {
			continue
		}
		get := func(k string) string {
			if v, ok := r.Stats[k]; ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
			return "0"
		}
		id := strings.TrimSpace(r.VideoID)
		id = strings.TrimPrefix(id, "export/")
		if !validVideoID(id) {
			id = ""
		}
		if id == "" {
			for _, link := range r.Links {
				if id = videoIDFromURL("wechat", link); id != "" {
					break
				}
			}
		}
		items = append(items, wechatRawItem{
			RowIndex: r.RowIndex, VideoID: id, VideoURL: wechatMediaURL(r.VideoURL), Title: title, PublishTime: ptime, Views: get("views"), Likes: get("likes"),
			Comments: get("comments"), Shares: get("shares"), Favorites: get("favorites"),
		})
	}
	textItems := parseWechatTextItems(wechatPageText(scope))
	if len(items) > 0 || len(textItems) == 0 {
		return items
	}
	return textItems
}

func wechatMediaURL(raw string) string {
	u, err := urlParse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return u.String()
}

const wechatOpenPreviewJS = `(index, expectedID) => {
  ` + wechatRowsJS + `
  const row = rows[index];
  if (!row) return false;
  const idSelector = '[data-video-id], [data-post-id], [data-export-id], [data-feed-id]';
  const idNode = row.matches(idSelector) ? row : row.querySelector(idSelector);
  const actualID = idNode && (idNode.getAttribute('data-video-id') || idNode.getAttribute('data-post-id') ||
    idNode.getAttribute('data-export-id') || idNode.getAttribute('data-feed-id'));
  if (actualID && actualID.replace(/^export\//, '') !== expectedID) return false;
  const target = row.querySelector('img, video, [class*="cover"], [style*="background-image"]') || row;
  target.scrollIntoView({block: 'center'});
  target.click();
  return true;
}`

const wechatPreviewMediaJS = `() => {
  const visible = (el) => !!el.getClientRects().length && getComputedStyle(el).visibility !== 'hidden';
  const readRoot = (root) => {
    for (const video of root.querySelectorAll('video#fullScreenVideo, .media-full-screen-wrap video')) {
      if (!visible(video)) continue;
      const sources = [video.currentSrc, video.src, video.getAttribute('src'),
        ...[...video.querySelectorAll('source')].map((source) => source.src || source.getAttribute('src'))];
      for (const raw of sources) {
        if (!raw) continue;
        try {
          const url = new URL(raw, location.href);
          if (url.protocol === 'http:' || url.protocol === 'https:') return {present: true, url: url.href};
        } catch (_) {}
      }
      return {present: true, url: ''};
    }
    return {present: false, url: ''};
  };
  const direct = readRoot(document);
  if (direct.present) return direct;
  ` + wechatRootsJS + `
  for (const root of roots.slice(1)) {
    const state = readRoot(root);
    if (state.present) return state;
  }
  return {present: false, url: ''};
}`

type wechatPreviewState struct {
	Present bool   `json:"present"`
	URL     string `json:"url"`
}

const wechatClosePreviewJS = `() => {
  const visible = (el) => !!el.getClientRects().length && getComputedStyle(el).visibility !== 'hidden';
  const namedClose = (el) => /close/i.test(String(el.className)) ||
    /^(?:×|✕|✖|关闭)$/.test((el.innerText || el.getAttribute('aria-label') || '').trim());
  const closeInRoot = (root) => {
    const modal = root.querySelector('.media-full-screen-wrap');
    if (!modal || !visible(modal)) return false;
    const controls = [modal, modal.parentElement, modal.parentElement?.parentElement, root].filter(Boolean).flatMap((el) =>
      [...el.querySelectorAll('button, [role="button"], [class*="close"], svg')]);
    const close = controls.find((el) => visible(el) && namedClose(el));
    if (close) { close.click(); return true; }
    return false;
  };
  if (closeInRoot(document)) return true;
  ` + wechatRootsJS + `
  for (const root of roots.slice(1)) {
    if (closeInRoot(root)) return true;
  }
  return false;
}`

func wechatPreviewStateOn(page, scope *rod.Page) wechatPreviewState {
	var state wechatPreviewState
	if wechatEvalJSON(scope, 2*time.Second, wechatPreviewMediaJS, &state) && state.Present {
		return state
	}
	if scope != page {
		_ = wechatEvalJSON(page, 2*time.Second, wechatPreviewMediaJS, &state)
	}
	return state
}

func wechatPreviewPresent(page *rod.Page) bool {
	return wechatPreviewStateOn(page, page).Present
}

func wechatClosePreview(page, scope *rod.Page) error {
	var clicked bool
	if !wechatEvalJSON(scope, 2*time.Second, wechatClosePreviewJS, &clicked) || !clicked {
		if scope != page {
			_ = wechatEvalJSON(page, 2*time.Second, wechatClosePreviewJS, &clicked)
		}
	}
	for i := 0; i < 5; i++ {
		if !wechatPreviewStateOn(page, scope).Present {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := page.Keyboard.Press(input.Escape); err != nil {
		return errF("关闭视频预览失败: %v", err)
	}
	for i := 0; i < 5; i++ {
		if !wechatPreviewStateOn(page, scope).Present {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errF("视频预览浮层未关闭")
}

func wechatPreviewURL(page *rod.Page, scope *rod.Page, rowIndex int, expectedID string) (string, error) {
	if wechatPreviewStateOn(page, scope).Present {
		return "", errF("第 %d 条视频打开前已有预览浮层", rowIndex+1)
	}
	var clicked bool
	if !wechatEvalJSON(scope, 5*time.Second, wechatOpenPreviewJS, &clicked, rowIndex, expectedID) || !clicked {
		return "", errF("第 %d 条视频的预览无法打开", rowIndex+1)
	}
	defer func() { _ = wechatClosePreview(page, scope) }()
	for i := 0; i < 15; i++ {
		state := wechatPreviewStateOn(page, scope)
		if mediaURL := wechatMediaURL(state.URL); mediaURL != "" {
			if err := wechatClosePreview(page, scope); err != nil {
				return "", err
			}
			return mediaURL, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return "", errF("第 %d 条视频的预览浮层没有 HTTP(S) video 地址", rowIndex+1)
}

func parseWechatAccount(text string) *Account {
	acc := &Account{}
	var lines []string
	for _, ln := range strings.Split(text, "\n") {
		if s := strings.TrimSpace(ln); s != "" {
			lines = append(lines, s)
		}
	}
	for i, ln := range lines {
		if ln == "视频号 · 助手" && i+1 < len(lines) {
			n := lines[i+1]
			acc.Name = &n
			break
		}
	}
	if m := wechatIDRe.FindStringSubmatch(text); m != nil {
		acc.SphID = &m[1]
		acc.ExternalID = &m[1]
	}
	if m := wechatFollowerRe.FindStringSubmatch(text); m != nil {
		v := toInt(m[1])
		acc.Followers = &v
	}
	return acc
}

func wechatHomeAccount(page *rod.Page) (*Account, error) {
	if err := page.Timeout(30 * time.Second).Navigate(wechatHomeURL); err != nil {
		return nil, errF("打开视频号首页失败: %v", err)
	}
	found := &Account{}
	for i := 0; i < 10; i++ {
		var text strings.Builder
		for _, frame := range listFrames(page) {
			text.WriteString(wechatPageText(frame))
			text.WriteByte('\n')
		}
		account := parseWechatAccount(text.String())
		if account.ExternalID != nil {
			found.ExternalID = account.ExternalID
			found.SphID = account.SphID
		}
		if account.Name != nil {
			found.Name = account.Name
		}
		found.Followers = account.Followers
		if found.ExternalID != nil && (found.Name != nil || i >= 4) {
			return found, nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	if found.ExternalID != nil {
		return found, nil
	}
	return nil, errF("未能从视频号首页识别视频号ID")
}

func findWechatContentFrame(page *rod.Page) *rod.Page {
	frames := listFrames(page)
	best, bestScore := frames[0], -1
	for _, fr := range frames {
		if probe, ok := probeWechatList(fr); ok {
			score := probe.Cards*100 + probe.Dates*10 + probe.Images
			if score > bestScore {
				best, bestScore = fr, score
			}
		}
	}
	if bestScore > 0 {
		return best
	}
	for _, fr := range frames {
		if strings.Contains(currentURL(fr), wechatListURL) {
			return fr
		}
	}
	best, bestLen := frames[0], len(wechatPageText(frames[0]))
	for _, fr := range frames[1:] {
		if t := wechatPageText(fr); len(t) > bestLen {
			bestLen, best = len(t), fr
		}
	}
	return best
}

func wechatPageText(page *rod.Page) string {
	result, err := safeEval(page, 3*time.Second, `() => {
  `+wechatRootsJS+`
  return roots.map((root, i) => i ? root.textContent || '' : document.body?.innerText || '').join('\n');
}`)
	if err != nil || result == nil {
		return ""
	}
	var text string
	if err := result.Value.Unmarshal(&text); err != nil {
		return ""
	}
	return text
}

func wechatEvalJSON(page *rod.Page, timeout time.Duration, js string, out interface{}, args ...interface{}) bool {
	result, err := safeEval(page, timeout, js, args...)
	if err != nil || result == nil {
		return false
	}
	return result.Value.Unmarshal(out) == nil
}

func waitWechatContentFrame(page *rod.Page, timeoutS int) *rod.Page {
	for i := 0; i < timeoutS; i++ {
		fr := findWechatContentFrame(page)
		if wechatVideoListReady(page) {
			return fr
		}
		time.Sleep(1 * time.Second)
	}
	return findWechatContentFrame(page)
}

func isWechatLoginPage(page *rod.Page) bool {
	if strings.Contains(currentURL(page), "login") {
		return true
	}
	for _, fr := range listFrames(page) {
		u := currentURL(fr)
		if strings.Contains(u, "login.html") || strings.Contains(u, "qrconnect") {
			return true
		}
	}
	return false
}

func wechatPlatformLoggedIn(rawURL string) bool {
	u, err := urlParse(rawURL)
	return err == nil && u.Hostname() == "channels.weixin.qq.com" &&
		(strings.TrimRight(u.Path, "/") == "/platform" || strings.HasPrefix(u.Path, "/platform/"))
}

func wechatVideoListReady(page *rod.Page) bool {
	for _, fr := range listFrames(page) {
		probe, ok := probeWechatList(fr)
		if ok && (probe.Cards > 0 || probe.Dates > 0 && probe.Images > 0 || strings.Contains(currentURL(fr), wechatListURL) && probe.ListText) {
			return true
		}
	}
	return false
}

func wechatOnHomePage(page *rod.Page) bool {
	u, err := urlParse(currentURL(page))
	return err == nil && u.Hostname() == "channels.weixin.qq.com" && strings.TrimRight(u.Path, "/") == "/platform" && wechatPageText(page) != ""
}

func waitWechatVideoList(page *rod.Page, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	stable := 0
	for time.Now().Before(deadline) {
		if isWechatLoginPage(page) {
			return false
		}
		if wechatVideoListReady(page) {
			stable++
			if stable >= 3 {
				return true
			}
		} else {
			stable = 0
		}
		if wechatOnHomePage(page) {
			return false
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

func clickWechatVideoList(page *rod.Page) bool {
	const clickMenuJS = `() => {
  const visible = (el) => !!el.getClientRects().length && getComputedStyle(el).visibility !== 'hidden';
  const links = [...document.querySelectorAll('a[href]')];
  const route = links.find((el) => {
    try { return visible(el) && new URL(el.href, location.href).pathname.includes('/platform/post/list'); }
    catch (_) { return false; }
  });
  if (route) { route.click(); return true; }
  const labels = new Set(['视频管理', '内容管理']);
  const candidates = [...document.querySelectorAll('a,button,[role="menuitem"],li,div')];
  const menu = candidates.find((el) => visible(el) && labels.has((el.innerText || '').trim()) && el.children.length < 4);
  if (menu) { menu.click(); return true; }
  return false;
}`
	for _, fr := range listFrames(page) {
		var clicked bool
		if wechatEvalJSON(fr, 3*time.Second, clickMenuJS, &clicked) && clicked {
			return true
		}
	}
	return false
}

func openWechatVideoList(page *rod.Page) error {
	if isWechatLoginPage(page) {
		return nil
	}
	if waitWechatVideoList(page, 2*time.Second) {
		return nil
	}
	if err := page.Timeout(30 * time.Second).Navigate(wechatListURL); err != nil {
		logErr("[wechat] 直接打开视频管理列表失败，尝试点击主页菜单:", err)
	}
	if waitWechatVideoList(page, 20*time.Second) {
		return nil
	}
	if isWechatLoginPage(page) {
		return nil
	}
	if !wechatOnHomePage(page) {
		logInfo("[wechat] 视频管理列表仍未加载，重新打开列表页；当前页面:", wechatDiagnostic(page))
		if err := page.Timeout(30 * time.Second).Navigate(wechatListURL); err == nil && waitWechatVideoList(page, 15*time.Second) {
			return nil
		}
	}
	if isWechatLoginPage(page) {
		return nil
	}
	logInfo("[wechat] 重新打开列表页后仍未加载，尝试点击主页菜单；当前页面:", wechatDiagnostic(page))
	if !clickWechatVideoList(page) {
		return errF("视频管理列表未加载，且未找到可点击的“视频管理”菜单；页面诊断: %s", wechatDiagnostic(page))
	}
	if waitWechatVideoList(page, 15*time.Second) {
		logInfo("[wechat] 已进入视频管理列表")
		return nil
	}
	return errF("点击主页菜单后仍未进入视频管理列表；页面诊断: %s", wechatDiagnostic(page))
}

func downloadQR(b *rod.Browser, rawURL string) ([]byte, error) {
	u, err := urlParse(rawURL)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", wechatUA)
	req.Header.Set("Referer", "https://open.weixin.qq.com/")
	if cookies, err := b.GetCookies(); err == nil {
		var parts []string
		for _, c := range cookies {
			d := strings.TrimPrefix(c.Domain, ".")
			if d != "" && strings.HasSuffix(u.Host, d) {
				parts = append(parts, c.Name+"="+c.Value)
			}
		}
		if len(parts) > 0 {
			req.Header.Set("Cookie", strings.Join(parts, "; "))
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errF("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

func wechatCaptureQR(page *rod.Page, b *rod.Browser, qrPath string) error {
	return captureWechatQR(page, b, qrPath, true)
}

func captureWechatQR(page *rod.Page, b *rod.Browser, qrPath string, wait bool) error {
	if dir := filepath.Dir(qrPath); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	qrSrc, qrFrame := "", (*rod.Page)(nil)
	for i := 0; i < 20; i++ {
		for _, fr := range listFrames(page) {
			var src string
			if evalJSON(fr, wechatQRSrcJS, &src) && src != "" {
				qrSrc, qrFrame = src, fr
				break
			}
		}
		if qrSrc != "" || !wait {
			break
		}
		time.Sleep(1 * time.Second)
	}
	if qrSrc == "" {
		if !wait {
			return errF("当前页面未找到登录二维码")
		}
		log.Println("警告：未能定位二维码图片，将保存整页截图作为兜底。")
		return saveScreenshot(page, false, qrPath)
	}
	fullURL := resolveURL(currentURL(qrFrame), qrSrc)
	if bin, err := downloadQR(b, fullURL); err == nil && len(bin) > 100 {
		if err := os.WriteFile(qrPath, bin, 0o644); err == nil {
			log.Printf("二维码已保存至: %s\n       来源: %s", qrPath, fullURL)
			return nil
		}
	} else if err != nil {
		log.Println("下载二维码失败:", err)
	}
	if qrFrame != nil {
		if el, err := qrFrame.Timeout(3 * time.Second).Element("img.web_qrcode_img, img.js_qrcode_img"); err == nil {
			if bin, err := scraper.SafeElementScreenshot(el, proto.PageCaptureScreenshotFormatPng, 0); err == nil && len(bin) > 0 {
				if err := os.WriteFile(qrPath, bin, 0o644); err != nil {
					return err
				}
				log.Printf("二维码已通过元素截图保存至: %s", qrPath)
				return nil
			}
		}
	}
	if !wait {
		return errF("登录二维码下载和截图均失败")
	}
	log.Println("元素截图失败，改用整页截图")
	if err := saveScreenshot(page, false, qrPath); err != nil {
		return err
	}
	log.Printf("整页截图已保存至: %s", qrPath)
	return nil
}

func refreshWechatQR(page *rod.Page, b *rod.Browser, path string, session *PendingLogin) error {
	if session.Stage() != scraper.LoginStageWaiting {
		return errF("当前不在等待扫码阶段")
	}
	if err := captureWechatQR(page, b, path, false); err != nil {
		return err
	}
	bin, err := os.ReadFile(path)
	if err != nil || len(bin) == 0 {
		return errF("读取登录二维码失败: %v", err)
	}
	_, _, msg := session.QR()
	session.UpdateQR(scraper.QRDataURL(bin), msg)
	return nil
}

func saveScreenshot(p *rod.Page, fullPage bool, path string) error {
	bin, err := p.Timeout(30*time.Second).Screenshot(fullPage, &proto.PageCaptureScreenshot{Format: proto.PageCaptureScreenshotFormatPng})
	if err != nil {
		return err
	}
	return os.WriteFile(path, bin, 0o644)
}

func keepWechatLoginAlive(page *rod.Page, b *rod.Browser, opts WechatOptions, session *PendingLogin, closeBrowser func()) {
	defer session.Finish()
	defer closeBrowser()
	deadline := time.Now().Add(loginWaitDuration())
	round := 0
	for time.Now().Before(deadline) {
		select {
		case <-opts.Cancel:
			return
		case <-scraper.BrowserServiceDone():
			return
		default:
		}
		if verification := scraper.DetectPhoneVerification(page, "wechat"); verification != nil {
			session.SetVerification(verification)
			select {
			case cmd := <-session.VerificationCommands():
				var err error
				if cmd.VerificationID != verification.ID {
					err = errF("验证码页面已切换")
				} else {
					err = scraper.ApplyVerification(page, cmd)
				}
				if err != nil {
					if path, screenshotErr := scraper.SaveVerificationFailureScreenshot(page, opts.StatusPath); screenshotErr == nil {
						logInfo("[wechat] 验证失败页面截图:", path)
						err = errF("%v；验证页面截图: %s", err, path)
					} else {
						logErr("[wechat] 保存验证失败截图失败:", screenshotErr)
					}
					logErr("[wechat] 验证码操作失败:", err)
				}
				session.CompleteVerification(cmd, err)
			default:
			}
		} else {
			session.SetVerification(nil)
		}
		u := currentURL(page)
		if scraper.DetectPhoneVerification(page, "wechat") == nil && wechatPlatformLoggedIn(u) {
			session.SetStage(LoginStageScanned, "已进入视频号首页，正在保存登录信息")
			time.Sleep(3 * time.Second)
			if err := scraper.SaveState(b, opts.CookiePath); err != nil {
				logErr("[wechat] 保存 cookie 失败:", err)
			} else {
				logInfo("[wechat] 扫码登录成功，cookie 已保存:", opts.CookiePath)
			}
			_ = os.Remove(opts.QRPath)
			if opts.LoginOnly {
				scraper.WriteStatus(opts.StatusPath, "", false, "登录成功")
				account, err := wechatHomeAccount(page)
				session.SetResult(wechatLoginResult(account), err)
				return
			}
			scraper.WriteStatus(opts.StatusPath, "", false, "登录成功，正在采集数据")
			session.SetStage(LoginStageScanned, "扫码成功，正在采集视频数据")
			res, err := collectWechat(page, b, opts)
			if err != nil {
				logErr("[wechat] 扫码后采集失败:", err)
				session.SetResult(nil, err)
			} else {
				logInfo("[wechat] 扫码后采集完成，条数:", res.VideoCount)
				session.SetResult(res, nil)
			}
			return
		}
		round++
		if verification := scraper.DetectPhoneVerification(page, "wechat"); verification != nil {
			time.Sleep(300 * time.Millisecond)
			continue
		}
		manual := false
		select {
		case <-session.QRRefreshRequests():
			manual = true
		default:
		}
		if manual || round%3 == 0 {
			err := refreshWechatQR(page, b, opts.QRPath, session)
			if manual {
				session.CompleteQRRefresh(err)
			}
		}
		select {
		case <-session.QRRefreshRequests():
			session.CompleteQRRefresh(refreshWechatQR(page, b, opts.QRPath, session))
		case <-time.After(5 * time.Second):
		}
	}
	_ = os.Remove(opts.QRPath)
	scraper.WriteStatus(opts.StatusPath, "", true, "扫码登录超时")
	session.SetOutcome(LoginStageTimeout, "扫码登录超时，请重新请求接口获取新的二维码")
	logInfo("[wechat] 等待扫码登录超时，浏览器已关闭")
}

type WechatOptions struct {
	CookiePath string
	ProfileDir string
	Headless   bool
	QRPath     string
	StatusPath string
	NoWaitScan bool
	LoginOnly  bool
	Cancel     <-chan struct{}
}

func wechatLoginResult(account *Account) *Result {
	return &Result{Platform: "wechat", Account: account, FetchedAt: nowStr(), Videos: []*Video{}, Message: "登录成功"}
}

func ScrapeWechat(opts WechatOptions) (res *Result, err error) {
	logInfo("[wechat] 开始登录检查和视频抓取")
	defer func() {
		if err != nil {
			logErr("[wechat] 登录或抓取失败:", err)
			scraper.WriteStatus(opts.StatusPath, "", true, "抓取失败: "+err.Error())
		}
	}()
	chrome := scraper.FindChrome()
	if chrome == "" {
		log.Println("未找到本机 Chrome，将使用 rod 自动下载的浏览器（服务器环境建议使用）")
	}
	state, err := scraper.LoadState(opts.CookiePath)
	if err != nil {
		return nil, err
	}
	select {
	case <-opts.Cancel:
		return nil, errF("登录连接已断开")
	case <-scraper.BrowserServiceDone():
		return nil, errF("浏览器服务正在关闭")
	default:
	}
	logInfo("[wechat] 正在启动浏览器")
	profileHasState := scraper.PrepareProfile(opts.ProfileDir)
	b, err := scraper.LaunchBrowser(scraper.BrowserOptions{
		Headless: opts.Headless, Bin: chrome, UserAgent: wechatUA,
		Args: wechatBrowserArgs, UserDataDir: opts.ProfileDir,
	})
	if err != nil {
		return nil, errF("浏览器启动失败: %v（配置目录 %s 可能被其他浏览器进程占用；可用 videoscraper cleanup 清理残留进程后重试）", err, opts.ProfileDir)
	}
	logInfo("[wechat] 浏览器启动完成，正在恢复登录会话")
	closeBrowser := scraper.CloseBrowserOnCancel(b, opts.Cancel)
	handedOff := false
	defer func() {
		if !handedOff {
			closeBrowser()
		}
	}()
	if profileHasState {
		logInfo("[wechat] 使用持久化浏览器配置:", opts.ProfileDir)
	}
	if cookies := state.ToRodCookies(); len(cookies) > 0 {
		if err := b.SetCookies(cookies); err != nil {
			return nil, errF("恢复视频号登录凭证失败: %v", err)
		}
	}
	if !profileHasState {
		scraper.ApplyStorage(b, state)
	}
	page, err := b.Page(proto.TargetCreateTarget{})
	if err != nil {
		return nil, err
	}
	if _, err := page.EvalOnNewDocument(wechatStealthJS); err != nil {
		return nil, err
	}
	_ = page.SetViewport(&proto.EmulationSetDeviceMetricsOverride{
		Width: 1440, Height: 900, DeviceScaleFactor: 1, Mobile: false,
	})
	if err := openWechatVideoList(page); err != nil {
		return nil, err
	}
	if opts.NoWaitScan {
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) && !isWechatLoginPage(page) && !wechatVideoListReady(page) {
			time.Sleep(250 * time.Millisecond)
		}
	} else {
		time.Sleep(4 * time.Second)
	}
	if isWechatLoginPage(page) {
		if opts.QRPath == "" {
			return nil, errF("登录已失效，且未指定 qr_path 无法截取二维码。")
		}
		logInfo("[wechat] 检测到登录失效，正在获取登录二维码")
		scraper.WriteStatus(opts.StatusPath, "", true, "登录已失效，等待扫码")
		if err := wechatCaptureQR(page, b, opts.QRPath); err != nil {
			return nil, errF("获取登录二维码失败: %v", err)
		}
		if opts.NoWaitScan {
			qrBin, _ := os.ReadFile(opts.QRPath)
			session := scraper.NewPendingLogin(scraper.QRDataURL(qrBin), opts.QRPath, "登录已过期，请扫描返回的二维码（二维码在后台持续等待，最长 10 分钟）")
			scraper.WriteStatus(opts.StatusPath, "", true, "等待扫码登录")
			logInfo("[wechat] 已返回二维码，浏览器保持运行等待扫码，最长", loginWaitDuration())
			handedOff = true
			go keepWechatLoginAlive(page, b, opts, session, closeBrowser)
			message := "登录已过期，请扫描返回的二维码；扫码成功后浏览器会自动保存登录状态并继续采集数据"
			if opts.LoginOnly {
				message = "登录已过期，请扫描返回的二维码；扫码成功后浏览器会自动保存登录状态"
			}
			return &Result{
				Platform: "wechat", FetchedAt: nowStr(), LoginRequired: true,
				QRImage: scraper.QRDataURL(qrBin), QRPath: opts.QRPath, Message: message, Session: session,
			}, nil
		}
		log.Println("【重要】请打开二维码图片扫码，脚本将等待 2 分钟...")
		ok := false
		for i := 0; i < 120; i++ {
			u := currentURL(page)
			if strings.Contains(u, "/platform") || strings.Contains(u, "/post/list") {
				ok = true
				break
			}
			time.Sleep(1 * time.Second)
		}
		if !ok {
			return nil, errF("等待扫码超时或失败（可能扫码太慢或未检测到跳转）")
		}
		logInfo("[wechat] 扫码登录成功")
		time.Sleep(3 * time.Second)
		if err := scraper.SaveState(b, opts.CookiePath); err != nil {
			logErr("保存 cookie 失败:", err)
		} else {
			log.Printf("新的 Cookie 已成功保存至: %s", opts.CookiePath)
		}
		_ = os.Remove(opts.QRPath)
		scraper.WriteStatus(opts.StatusPath, "", false, "登录成功")
		if opts.LoginOnly {
			account, err := wechatHomeAccount(page)
			if err != nil {
				return nil, err
			}
			return wechatLoginResult(account), nil
		}
		logInfo("[wechat] 正在打开视频管理列表")
		if err := openWechatVideoList(page); err != nil {
			return nil, err
		}
		if !strings.Contains(currentURL(page), wechatListURL) {
			time.Sleep(4 * time.Second)
		}
	}
	if opts.LoginOnly {
		scraper.WriteStatus(opts.StatusPath, "", false, "登录成功")
		account, err := wechatHomeAccount(page)
		if err != nil {
			return nil, err
		}
		return wechatLoginResult(account), nil
	}
	return collectWechat(page, b, opts)
}

func wechatDiagnostic(page *rod.Page) string {
	var parts []string
	for _, fr := range listFrames(page) {
		probe, ok := probeWechatList(fr)
		if !ok {
			continue
		}
		parts = append(parts, fmt.Sprintf("url=%q cards=%d images=%d dates=%d shadow_roots=%d iframes=%d text=%q", currentURL(fr), probe.Cards, probe.Images, probe.Dates, probe.ShadowRoots, probe.Iframes, probe.Text))
	}
	return strings.Join(parts, "; ")
}

func collectWechat(page *rod.Page, b *rod.Browser, opts WechatOptions) (*Result, error) {
	startedAt := time.Now()
	logInfo("[wechat] 正在打开视频管理列表")
	if err := openWechatVideoList(page); err != nil {
		return nil, err
	}
	if !strings.Contains(currentURL(page), wechatListURL) {
		time.Sleep(4 * time.Second)
	}
	logInfo("[wechat] 等待视频管理列表加载")
	scope := waitWechatContentFrame(page, 15)
	if !wechatVideoListReady(page) {
		return nil, errF("视频管理列表未加载，停止采集；页面诊断: %s", wechatDiagnostic(page))
	}
	collectItems := func() []wechatRawItem {
		var best []wechatRawItem
		for _, fr := range listFrames(page) {
			if items := extractWechatItems(fr); len(items) > len(best) {
				best = items
				scope = fr
			}
		}
		return best
	}
	videos := collectItems()
	for i := 0; i < 10 && len(videos) == 0; i++ {
		time.Sleep(1 * time.Second)
		videos = collectItems()
	}
	stable := 0
	for i := 0; i < 30 && len(videos) > 0; i++ {
		_, _ = safeEval(scope, 5*time.Second, wechatScrollJS)
		time.Sleep(1500 * time.Millisecond)
		newItems := collectItems()
		if len(newItems) > len(videos) {
			videos = newItems
			stable = 0
		} else {
			if len(newItems) == len(videos) {
				videos = newItems
			}
			stable++
			if stable >= 2 {
				break
			}
		}
	}
	if len(videos) == 0 {
		logInfo("[wechat] 列表为空，重新加载列表页重试一次")
		if err := page.Timeout(30 * time.Second).Navigate(wechatListURL); err == nil {
			time.Sleep(4 * time.Second)
			_ = waitWechatContentFrame(page, 10)
			for i := 0; i < 10 && len(videos) == 0; i++ {
				time.Sleep(1 * time.Second)
				videos = collectItems()
			}
		}
	}
	text := wechatPageText(scope)
	if m := wechatCountRe.FindStringSubmatch(text); m != nil {
		if n, _ := strconv.Atoi(m[1]); n != len(videos) {
			log.Printf("提示: 页面显示视频数 %s，本次解析 %d 条", m[1], len(videos))
		}
	}
	logInfo("[wechat] 列表采集完成，条数:", len(videos))
	if len(videos) == 0 {
		return nil, errF("视频列表未识别，无法确认采集结果；页面诊断: %s", wechatDiagnostic(page))
	}
	missingIDs := 0
	for _, video := range videos {
		if !validVideoID(video.VideoID) {
			missingIDs++
		}
	}
	if missingIDs > 0 {
		return nil, errF("已识别到 %d 条视频，但有 %d 条缺少视频ID，停止保存；页面诊断: %s", len(videos), missingIDs, wechatDiagnostic(page))
	}
	for i := range videos {
		mediaURL, err := wechatPreviewURL(page, scope, videos[i].RowIndex, videos[i].VideoID)
		if err != nil {
			return nil, errF("提取第 %d/%d 条视频的媒体地址失败: %v", i+1, len(videos), err)
		}
		videos[i].VideoURL = mediaURL
		logInfo("[wechat] 已提取视频预览媒体地址:", i+1, "/", len(videos))
	}
	var accountText strings.Builder
	for _, fr := range listFrames(page) {
		accountText.WriteString(wechatPageText(fr))
		accountText.WriteByte('\n')
	}
	account := parseWechatAccount(accountText.String())
	if err := scraper.SaveState(b, opts.CookiePath); err != nil {
		logErr("保存 cookie 失败:", err)
	}
	logInfo("[wechat] 视频抓取完成，条数:", len(videos), "耗时:", time.Since(startedAt).Round(time.Millisecond))
	scraper.WriteStatus(opts.StatusPath, "", false, "抓取完成")
	result := &Result{
		Platform: "wechat", Account: account, FetchedAt: nowStr(),
		VideoCount: len(videos), Videos: []*Video{},
	}
	for _, v := range videos {
		views := toInt(v.Views)
		likes := toInt(v.Likes)
		comments := toInt(v.Comments)
		shares := toInt(v.Shares)
		favorites := toInt(v.Favorites)
		result.Videos = append(result.Videos, &Video{
			VideoID: v.VideoID, VideoURL: v.VideoURL, Title: v.Title, PublishTime: v.PublishTime,
			Views: &views, Likes: &likes, Comments: &comments,
			Shares: &shares, Favorites: &favorites,
		})
	}
	return result, nil
}
