package douyin

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Strugglingtt/MediaPlatforms-Kit/scraper"
	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
)

const douyinHome = "https://creator.douyin.com/creator-micro/home"

const rowsJS = `() => {
  const date = /(?:^|[^\d])(?:20\d{2}[-/.年]\d{1,2}[-/.月]\d{1,2}日?)(?:\s*\d{1,2}:\d{2})?(?!\d)/;
  const visible = e => !!(e.getClientRects().length) && getComputedStyle(e).visibility !== 'hidden';
  const text = e => (e.innerText || '').trim();
  const cards = [...document.querySelectorAll('div[class*="video-card-new-"], article[class*="creator-work-card-"]')]
    .filter(e => visible(e) && e.querySelector('[class*="info-time-"], [class*="creator-work-card__publish-"]') &&
      e.querySelector('[class*="metric-container-"]'));
  const candidates = cards.length ? cards : [...document.querySelectorAll('article, li, tr, [role="row"]')]
    .filter(e => visible(e) && date.test(text(e)) && text(e).length < 900);
  if (!cards.length) for (const e of document.querySelectorAll('div')) {
    if (!visible(e) || !e.parentElement || !date.test(text(e)) || text(e).length > 900) continue;
    const peers = [...e.parentElement.children].filter(x => x.tagName === e.tagName && visible(x) && date.test(text(x)));
    const singleCard = /编辑作品|设置权限|作品置顶|删除作品/.test(text(e)) &&
      /播放|点赞|评论|分享/.test(text(e));
    if ((peers.length >= 2 || singleCard) && !peers.some(x => x !== e && e.contains(x))) candidates.push(e);
  }
  const allCandidates = candidates;
  const rows = [];
  const cachedIDs = window.__douyinCardIDs ||= new WeakMap();
  for (const e of allCandidates) {
    if (!cards.length && allCandidates.some(x => x !== e && e.contains(x) && text(x).length >= 10)) continue;
    const lines = text(e).split(/\n+/).map(s => s.trim()).filter(Boolean);
    const when = lines.find(s => date.test(s));
    if (!when) continue;
    const uiText = /^(?:视频管理|内容管理|作品管理|编辑(?:作品)?|设置权限|删除(?:作品|视频)?|查看(?:数据)?|数据分析|置顶(?:作品)?|作品置顶|已发布|审核中|审核未通过|私密|仅自己可见|公开|草稿|发布失败|设为置顶)$/;
    const validTitle = s => {
      const value = s.replace(/\s+/g, ' ').trim();
      return value.length > 2 && value.length < 200 && !date.test(value) &&
        !/^[\d\s:：.,，.万亿%-]+$/.test(value) && !uiText.test(value);
    };
    const i = lines.indexOf(when);
    const card = cards.includes(e);
    const titleNode = card && (e.querySelector('[class*="creator-work-card__title-"]') || e.querySelector('[class*="info-title-text-"]') || e.querySelector('[class*="info-title-"]'));
    const title = card ? titleNode ? text(titleNode) : '' :
      lines.slice(0, i).find(validTitle);
    const hadUiWord = lines.slice(0, i).some(s => uiText.test(s));
    if ((!card && lines.length > 45) || !lines.some(s => /(?:播放|点赞|评论|分享|转发|收藏)/.test(s))) continue;
    const cover = card && e.querySelector('[class*="video-card-cover-"]');
    const coverURL = cover && (cover.style.backgroundImage.match(/url\(["']?([^"')]+)/) || [])[1];
    const imageURL = e.querySelector('[class*="creator-work-card__cover-"] img')?.src || '';
    const rowKey = (coverURL || imageURL) ? (coverURL || imageURL).split('?')[0] : '';
    const idNode = e.matches('[data-video-id], [data-aweme-id], [data-awemeid]') ? e : e.querySelector('[data-video-id], [data-aweme-id], [data-awemeid]');
    const domId = idNode ? (idNode.getAttribute('data-video-id') || idNode.getAttribute('data-aweme-id') || idNode.getAttribute('data-awemeid') || '') : '';
    const links = [...e.querySelectorAll('a[href]')].map(a => a.href);
    let linkId = '';
    for (const href of links) {
      try {
        const url = new URL(href, location.href);
        const queryId = ['modal_id', 'aweme_id', 'video_id'].map(key => url.searchParams.get(key) || '').find(id => /^\d{10,}$/.test(id));
        const pathId = url.pathname.match(/\/(?:video|note)\/(\d{10,})(?:\/|$)/);
        linkId = queryId || (pathId && pathId[1]) || '';
        if (linkId) break;
      } catch (error) {}
    }
    const publishTime = (when.match(date) || [])[0].trim();
    const expected = publishTime.match(/20\d{2}|\d{1,2}/g).map(Number);
    const matchesTime = value => {
      const stamp = Number(value);
      if (!Number.isFinite(stamp) || stamp <= 0) return false;
      const d = new Date((stamp > 1e12 ? stamp : stamp * 1000) + 8 * 3600000);
      return d.getUTCFullYear() === expected[0] && d.getUTCMonth() + 1 === expected[1] &&
        d.getUTCDate() === expected[2] && (expected.length < 5 ||
        d.getUTCHours() === expected[3] && d.getUTCMinutes() === expected[4]);
    };
    const fiberKey = Object.keys(e).find(k => k.startsWith('__reactFiber$'));
    const fiber = fiberKey && e[fiberKey];
    const props = fiber && (fiber.memoizedProps || fiber.pendingProps);
    const signature = JSON.stringify([publishTime, rowKey, title]);
    const cachedID = cachedIDs.get(e);
    const cacheValid = cachedID && cachedID.signature === signature &&
      cachedID.fiber === fiber && cachedID.props === props;
    let fiberId = cacheValid ? cachedID.id : '';
    const resolveFiber = !domId && !linkId && !fiberId;
    for (let element = e, level = 0; element && level < (card ? 2 : 4) && resolveFiber && !fiberId; element = element.parentElement, level++) {
      const ids = new Set();
      for (const key of Object.keys(element).filter(k => k.startsWith('__reactFiber$'))) {
        const root = element[key];
        const queue = [root];
        const seen = new Set();
        while (queue.length && seen.size < 350) {
          const node = queue.shift();
          if (!node || seen.has(node)) continue;
          seen.add(node);
          const propQueue = [node.memoizedProps || node.pendingProps];
          const propSeen = new Set();
          while (propQueue.length && propSeen.size < 500) {
            const value = propQueue.pop();
            if (!value || typeof value !== 'object' || propSeen.has(value)) continue;
            propSeen.add(value);
            const awemeId = String(value.aweme_id || value.awemeId || value.item_id || value.itemId ||
              value.video_id || value.videoId || '');
            const created = value.create_time || value.createTime || value.publish_time;
            if (/^\d{10,}$/.test(awemeId) && (matchesTime(created) || (level === 0 && !created))) {
              const desc = String(value.desc || value.description || '').replace(/\s+/g, ' ').trim();
              // Props attached to this card cannot belong to another card. Ancestor props
              // may contain the whole list, so retain the description check there.
              if ((card && level === 0) || (title ? desc.includes(title.replace(/\s+/g, ' ')) || /^\d+张图$/.test(title) : !desc))
                ids.add(awemeId);
            }
            if (Array.isArray(value)) {
              for (const child of value) propQueue.push(child);
            } else {
              for (const [name, child] of Object.entries(value)) {
                if (name !== 'stateNode' && name !== 'return' && name !== '_owner' && name !== '_store')
                  propQueue.push(child);
              }
            }
          }
          if (node.child) queue.push(node.child);
          if (node !== root && node.sibling) queue.push(node.sibling);
        }
      }
      if (ids.size === 1) fiberId = [...ids][0];
      if (ids.size > 1) break;
    }
    if (resolveFiber && fiberId) cachedIDs.set(e, {id: fiberId, signature, fiber, props});
    if (!card && !title && !hadUiWord && !domId && !fiberId) continue;
    rows.push({video_id: domId || linkId || fiberId,
      links,
      row_key: rowKey, title: title ? title.replace(/\s+/g, ' ').trim() : '', publish_time: publishTime, lines});
  }
  return rows;
}`

const qrJS = `() => {
  const matches = [];
  for (const e of document.querySelectorAll('img, canvas')) {
    const b = e.getBoundingClientRect();
    if (b.width < 90 || b.height < 90 || b.width > 700 || b.height > 700 ||
        b.width / b.height < .65 || b.width / b.height > 1.5 ||
        !e.getClientRects().length || getComputedStyle(e).visibility === 'hidden') continue;
    const nearby = (e.parentElement && e.parentElement.parentElement && e.parentElement.parentElement.innerText || '').slice(0, 250);
    const attrs = [e.alt, e.title, e.id, e.className, e.parentElement && e.parentElement.className].join(' ');
    const score = /二维码|扫码|登录|QR/i.test(nearby) ? 2 : 0;
    if (score || /二维码|扫码|QR/i.test(attrs)) matches.push({index: [...document.querySelectorAll('img, canvas')].indexOf(e), score});
  }
  return matches.sort((a, b) => b.score - a.score);
}`

const qrValidJS = `() => {
  const attrs = [this.alt, this.title, this.id, this.className,
    this.parentElement && this.parentElement.className].join(' ');
  if (/avatar|头像/i.test(attrs)) return false;
  if (this.tagName === 'CANVAS') return true;
  const src = this.getAttribute('src') || '';
  if (/^(data:|blob:)/i.test(src)) return true;
  if (/qr[_-]?code|二维码/i.test(src + ' ' + attrs)) return true;
  return false;
}`

const qrExpiredJS = `() => {
  const t = (document.body && document.body.innerText) || '';
  return /二维码已(经)?(过期|失效)|二维码失效|刷新二维码/.test(t);
}`

const qrRefreshJS = `() => {
  const visible = e => !!(e.getClientRects().length) && getComputedStyle(e).visibility !== 'hidden';
  const cands = [];
  const walk = root => {
    if (!root || !root.querySelectorAll) return;
    for (const e of root.querySelectorAll('button, a, div, span, p')) {
      const t = (e.innerText || '').replace(/\s+/g, '');
      if (!visible(e) || !t || t.length > 12) continue;
      if (/点击刷新|刷新二维码|重新刷新|二维码失效/.test(t)) cands.push(e);
    }
  };
  walk(document);
  if (!cands.length) return null;
  let best = cands[0], bestArea = Infinity;
  for (const e of cands) {
    const r = e.getBoundingClientRect();
    const area = r.width * r.height;
    if (area > 0 && area < bestArea) { best = e; bestArea = area; }
  }
  return best;
}`

const qrCoveredJS = `() => {
  const pat = /二维码失效|已过期|点击刷新|刷新二维码/;
  const r = this.getBoundingClientRect();
  const cx = r.left + r.width / 2, cy = r.top + r.height / 2;
  try {
    for (const e of document.elementsFromPoint(cx, cy)) {
      if (pat.test(e.innerText || '')) return true;
    }
  } catch (err) {}
  let p = this.parentElement;
  for (let i = 0; i < 4 && p; i++, p = p.parentElement) {
    if (pat.test(p.innerText || '')) return true;
  }
  return false;
}`

const qrReadyJS = `() => {
  if (this.tagName === 'IMG') return this.complete && this.naturalWidth > 0;
  if (!this.width || !this.height) return false;
  try {
    const pixels = this.getContext('2d').getImageData(0, 0, this.width, this.height).data;
    return pixels.some((value, index) => index % 4 === 3 && value > 0);
  } catch { return false; }
}`

const qrTopmostJS = `() => {
  const r = this.getBoundingClientRect();
  const el = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
  return !!el && (el === this || this.contains(el) || el.contains(this));
}`

const verificationQRContextJS = `() => {
  const t = (document.body && document.body.innerText || '').replace(/\s+/g, '');
  return /身份验证|安全验证|双重校验|二次验证|手机刷脸验证|接收短信验证码|发送短信验证/.test(t);
}`

const creatorContentJS = `() => {
  const text = (document.body && document.body.innerText) || '';
  return /(?:粉丝数|粉丝|作品数|获赞数|总播放量)\s*[:：]?\s*\d[\d,.]*\s*[万亿]?/.test(text);
}`

const douyinScrollJS = `() => {
  const root = document.scrollingElement;
  const worksTab = [...document.querySelectorAll('[class*="manage-v2-content-tabs-"] button')]
    .find(el => /作品\s*\(\s*\d+\s*\)/.test(el.innerText || ''));
  const total = Number((worksTab?.innerText || '').match(/作品\s*\(\s*(\d+)\s*\)/)?.[1] || 0);
  const cards = [...document.querySelectorAll('div[class*="video-card-new-"], article[class*="creator-work-card-"]')]
    .filter(el => el.getClientRects().length && getComputedStyle(el).visibility !== 'hidden').length;
  const card = document.querySelector('div[class*="video-card-new-"], article[class*="creator-work-card-"]') ||
    [...document.querySelectorAll('article, li, tr, [role="row"]')].find(el =>
      el.getClientRects().length && /20\d{2}[-/.年]\d{1,2}[-/.月]\d{1,2}/.test(el.innerText || ''));
  let scroller = root;
  for (let el = card?.parentElement; el && el !== document.body; el = el.parentElement) {
    if (el.clientHeight > 150 && el.scrollHeight > el.clientHeight + 80 &&
        /auto|scroll/.test(getComputedStyle(el).overflowY)) {
      scroller = el;
      break;
    }
  }
  if (!card) {
    const containers = [...document.querySelectorAll('*')].filter(el =>
      el.getClientRects().length && el.clientHeight > 150 &&
      el.scrollHeight > el.clientHeight + 80 && /auto|scroll/.test(getComputedStyle(el).overflowY));
    scroller = containers.find(el => /20\d{2}[-/.年]\d{1,2}[-/.月]\d{1,2}/.test(el.innerText || '')) || root;
  }
  const before = scroller.scrollTop;
  scroller.scrollTop = Math.min(scroller.scrollHeight - scroller.clientHeight,
    before + Math.max(120, Math.floor(scroller.clientHeight * .9)));
  const moved = scroller.scrollTop > before + 1;
  const atBottom = scroller.scrollTop + scroller.clientHeight >= scroller.scrollHeight - 2;
  return {moved, at_bottom: atBottom, total, cards,
    ended: /没有更多(?:作品|视频|内容)|已经到底了|已加载全部|没有更多了/.test(document.body?.innerText || '')};
}`

const menuHasJS = `(label) => {
  const visible = e => !!(e.getClientRects().length) && getComputedStyle(e).visibility !== 'hidden';
  for (const e of document.querySelectorAll('*')) {
    if ((e.innerText || '').trim() === label && visible(e)) return true;
  }
  return false;
}`

const menuClickJS = `(label) => {
  const visible = e => !!(e.getClientRects().length) && getComputedStyle(e).visibility !== 'hidden';
  let target = null;
  for (const e of document.querySelectorAll('*')) {
    if ((e.innerText || '').trim() !== label || !visible(e)) continue;
    if (!target || target.contains(e)) target = e;
  }
  if (!target) return false;
  target.click();
  return true;
}`

type Result = scraper.Result
type Video = scraper.Video
type Account = scraper.Account
type PendingLogin = scraper.PendingLogin

const (
	LoginStageScanned = scraper.LoginStageScanned
	LoginStageTimeout = scraper.LoginStageTimeout
	dyNumber          = scraper.DyNumber
)

var (
	logInfo           = scraper.LogInfo
	logErr            = scraper.LogErr
	errf              = scraper.Errf
	nowStr            = scraper.NowStr
	loginWaitDuration = scraper.LoginWaitDuration
	parseNumber       = scraper.ParseNumber
	validVideoID      = scraper.ValidVideoID
	videoIDFromURL    = scraper.VideoIDFromURL
	listFrames        = scraper.ListFrames
	evalJSON          = scraper.EvalJSON
	evalText          = scraper.EvalText
	currentURL        = scraper.CurrentURL
	safeEval          = scraper.SafeEval
	safeElementEval   = scraper.SafeElementEval
	loadState         = scraper.LoadState
	launchBrowser     = scraper.LaunchBrowser
	WriteStatus       = scraper.WriteStatus
	SaveState         = scraper.SaveState
	ApplyStorage      = scraper.ApplyStorage
	QRDataURL         = scraper.QRDataURL
	newPendingLogin   = scraper.NewPendingLogin
)

const maxDouyinSMSChoiceAttempts = 3

type douyinSMSChoiceRetry struct {
	attempts int
	next     time.Time
	reported bool
}

func (r *douyinSMSChoiceRetry) ready(v *scraper.LoginVerification, now time.Time) bool {
	if v == nil || v.Method != "choice" || v.Action != "select_sms" ||
		(v.Step != "select_sms" && v.Step != "selected") || v.ID == "" {
		return false
	}
	return r.attempts < maxDouyinSMSChoiceAttempts && !now.Before(r.next)
}

func (r *douyinSMSChoiceRetry) attempted(now time.Time) {
	r.attempts++
	r.next = now.Add(3 * time.Second)
}

func autoSelectDouyinSMS(page *rod.Page, verification *scraper.LoginVerification) error {
	if verification == nil || verification.Method != "choice" || (verification.Step != "select_sms" && verification.Step != "selected") || verification.Action != "select_sms" {
		return errf("当前不是短信验证方式选择页")
	}
	if selected, reason := scraper.SelectSMSVerificationState(page); !selected {
		return errf("%s", reason)
	}
	return nil
}

func douyinVerificationFailure(page *rod.Page, statusPath string, cause error) error {
	path, err := scraper.SaveVerificationFailureScreenshot(page, statusPath)
	if err != nil {
		logErr("[douyin] 保存验证失败截图失败:", err)
		return cause
	}
	logInfo("[douyin] 验证失败页面截图:", path)
	return errf("%v；验证页面截图: %s", cause, path)
}

func keepDouyinLoginAlive(page *rod.Page, b *rod.Browser, opts DouyinOptions, session *PendingLogin, closeBrowser func()) {
	defer session.Finish()
	defer closeBrowser()

	deadline := time.Now().Add(loginWaitDuration())
	round := 0
	var autoChoiceRetry douyinSMSChoiceRetry
	verificationDiagnosticSaved := false
	for time.Now().Before(deadline) {
		select {
		case <-opts.Cancel:
			return
		case <-scraper.BrowserServiceDone():
			return
		default:
		}
		verification := scraper.DetectPhoneVerification(page, "douyin")
		if verification == nil {
			verification = scraper.DetectSMSVerificationChoice(page)
		}
		verificationQR := false
		switch {
		case verification != nil:
			verificationDiagnosticSaved = false
			session.SetVerification(verification)
			if autoChoiceRetry.ready(verification, time.Now()) {
				autoChoiceRetry.attempted(time.Now())
				cmd := scraper.VerificationCommand{VerificationID: verification.ID, Action: "select_sms"}
				err := autoSelectDouyinSMS(page, verification)
				if err != nil {
					if autoChoiceRetry.attempts == maxDouyinSMSChoiceAttempts {
						autoChoiceRetry.reported = true
						err = douyinVerificationFailure(page, opts.StatusPath, errf("重复选择接收短信验证码 %d 次后仍未进入验证码输入页: %v", autoChoiceRetry.attempts, err))
					} else {
						err = errf("仍在身份验证方式选择页，正在重新选择接收短信验证码（%d/%d）: %v", autoChoiceRetry.attempts, maxDouyinSMSChoiceAttempts, err)
					}
					logErr("[douyin] 自动选择短信验证失败:", err)
				} else {
					logInfo("[douyin] 已点击接收短信验证码，身份验证选择页已切换")
				}
				session.CompleteVerification(cmd, err)
			}
			if verification.Method == "choice" && autoChoiceRetry.attempts == maxDouyinSMSChoiceAttempts &&
				!autoChoiceRetry.reported && !time.Now().Before(autoChoiceRetry.next) && scraper.SMSVerificationChoiceVisible(page) {
				autoChoiceRetry.reported = true
				err := douyinVerificationFailure(page, opts.StatusPath, errf("重复选择接收短信验证码 %d 次后仍停留在身份验证方式选择页", maxDouyinSMSChoiceAttempts))
				session.SetStage(scraper.LoginStageVerification, err.Error())
			}
			select {
			case cmd := <-session.VerificationCommands():
				var err error
				if cmd.VerificationID != verification.ID {
					err = errf("验证码页面已切换")
				} else if cmd.Action == "select_sms" {
					if verification.Method != "choice" {
						err = errf("验证码页面已切换")
					} else if selected, reason := scraper.SelectSMSVerificationState(page); !selected {
						err = errf("%s", reason)
					}
				} else if verification.Method != "sms" {
					err = errf("验证码页面已切换")
				} else {
					err = scraper.ApplyVerification(page, cmd)
					if err == nil && cmd.Action == "submit" {
						err = confirmDouyinSMSSubmission(page, opts.StatusPath, 6*time.Second)
					}
				}
				if err != nil {
					err = douyinVerificationFailure(page, opts.StatusPath, err)
					logErr("[douyin] 验证码操作失败:", err)
				}
				session.CompleteVerification(cmd, err)
			default:
			}
		case onVerificationQRPage(page):
			verificationQR = true
			if !captureVerificationQR(page, session) {
				session.SetVerification(nil)
				message := "已进入身份验证页面，但暂未识别到可操作的验证方式"
				if !verificationDiagnosticSaved {
					verificationDiagnosticSaved = true
					if path, screenshotErr := scraper.SaveVerificationFailureScreenshot(page, opts.StatusPath); screenshotErr == nil {
						message += "；页面截图已保存: " + path
						logInfo("[douyin] 身份验证页未识别到可操作校验，页面截图:", path, "页面文本:", verificationPageSnippet(page))
					} else {
						message += "；保存页面截图失败: " + screenshotErr.Error()
						logErr("[douyin] 身份验证页未识别到可操作校验，截图失败:", screenshotErr, "页面文本:", verificationPageSnippet(page))
					}
				}
				session.SetStage(scraper.LoginStageVerification, message)
			}
		default:
			verificationDiagnosticSaved = false
			session.SetVerification(nil)
		}
		found := waitDouyinMenu(page, 1)
		if found == nil && verification == nil && !verificationQR && findDouyinQR(page) == nil {
			if account := douyinHomeAccountOnce(page); account.ExternalID != nil {
				found = page
			}
		}
		if found != nil {
			session.SetStage(LoginStageScanned, "已识别到账号首页，正在保存登录信息")
			if e := SaveState(b, opts.CookiePath); e != nil {
				logErr("[douyin] 保存 cookie 失败: " + e.Error())
			} else {
				logInfo("[douyin] 扫码登录成功，cookie 已保存:", opts.CookiePath)
			}
			_ = os.Remove(opts.QRPath)
			if opts.LoginOnly {
				WriteStatus(opts.StatusPath, "douyin", false, "登录成功")
				account := douyinHomeAccount(page)
				logDouyinLoginAccountMetadata(page, account)
				if account.ExternalID == nil {
					session.SetResult(nil, errf("未能从抖音首页识别抖音号ID"))
					return
				}
				loginResult := douyinLoginResult()
				loginResult.Account = account
				session.SetResult(loginResult, nil)
				return
			}
			WriteStatus(opts.StatusPath, "douyin", false, "登录成功，正在采集数据")
			session.SetStage(LoginStageScanned, "扫码成功，正在采集视频数据")

			t0 := time.Now()
			res, err := collectDouyin(page, b, opts)
			if err != nil {
				logErr("[douyin] 扫码后采集失败:", err)
				session.SetResult(nil, err)
			} else {
				logInfo("[douyin] 扫码后采集完成，条数:", res.VideoCount, "耗时:", time.Since(t0).Round(time.Millisecond))
				session.SetResult(res, nil)
			}
			return
		}
		select {
		case <-session.QRRefreshRequests():
			var refreshErr error
			if verificationQR {
				refreshErr = refreshDouyinVerificationQR(page, session)
			} else if session.Stage() != scraper.LoginStageWaiting {
				refreshErr = errf("当前不在等待扫码阶段")
			} else {
				refreshErr = updateDouyinQR(page, session, true)
			}
			session.CompleteQRRefresh(refreshErr)
		default:
		}
		round++
		if verificationQR || verification != nil || scraper.SMSVerificationChoiceVisible(page) {
			time.Sleep(300 * time.Millisecond)
			continue
		}
		if round%3 == 0 {
			refreshDouyinQR(page, session)
		}
	}
	_ = os.Remove(opts.QRPath)
	WriteStatus(opts.StatusPath, "douyin", true, "扫码登录超时")
	session.SetOutcome(LoginStageTimeout, "扫码登录超时，请重新请求接口获取新的二维码")
	logInfo("[douyin] 等待扫码登录超时，浏览器已关闭")
}

type rowRaw struct {
	VideoID     string   `json:"video_id"`
	RowKey      string   `json:"row_key"`
	Links       []string `json:"links"`
	Title       string   `json:"title"`
	PublishTime string   `json:"publish_time"`
	Lines       []string `json:"lines"`
}

var dyMetricsLabels = []struct {
	Key   string
	Words []string
}{
	{"views", []string{"播放量", "播放"}},
	{"likes", []string{"点赞量", "点赞"}},
	{"comments", []string{"评论量", "评论"}},
	{"shares", []string{"分享量", "分享", "转发"}},
	{"favorites", []string{"收藏量", "收藏"}},
}

var labelReCache = map[string]*regexp.Regexp{}

func labelRe(label string) *regexp.Regexp {
	if re, ok := labelReCache[label]; ok {
		return re
	}
	q := regexp.QuoteMeta(label)
	re := regexp.MustCompile(`^\s*(?:` + q + `\s*[:：]?\s*` + dyNumber + `|` + dyNumber + `\s*` + q + `)\s*$`)
	labelReCache[label] = re
	return re
}

func parseRow(row rowRaw) *Video {
	metrics := map[string]*int64{
		"views": nil, "likes": nil, "comments": nil, "shares": nil, "favorites": nil,
	}
	for _, m := range dyMetricsLabels {
		for i, line := range row.Lines {
			for _, label := range m.Words {
				if line == label && i+1 < len(row.Lines) {
					metrics[m.Key] = parseNumber(row.Lines[i+1])
				} else if g := labelRe(label).FindStringSubmatch(line); g != nil {
					if v := parseNumber(g[1]); v != nil {
						metrics[m.Key] = v
					} else {
						metrics[m.Key] = parseNumber(g[2])
					}
				}
				if metrics[m.Key] != nil {
					break
				}
			}
			if metrics[m.Key] != nil {
				break
			}
		}
	}
	id := strings.TrimSpace(row.VideoID)
	if !validVideoID(id) {
		id = ""
	}
	if id == "" {
		for _, link := range row.Links {
			if id = videoIDFromURL("douyin", link); id != "" {
				break
			}
		}
	}
	return &Video{
		VideoID: id, Title: row.Title, PublishTime: row.PublishTime,
		Views: metrics["views"], Likes: metrics["likes"], Comments: metrics["comments"],
		Shares: metrics["shares"], Favorites: metrics["favorites"],
	}
}

var douyinNameRe = regexp.MustCompile(`^(?:账号名称|抖音号名称|昵称)\s*[:：]\s*(.*)$`)
var douyinNameLabelRe = regexp.MustCompile(`^(?:账号名称|抖音号名称|昵称)\s*[:：]?$`)
var douyinFollowerRe = regexp.MustCompile(`(?:粉丝数|粉丝)\s*[:：]?\s*` + dyNumber)
var douyinAccountIDRe = regexp.MustCompile(`(?im)^\s*抖音号(?:\s*ID)?\s*[:：]?\s*([A-Za-z0-9._-]{2,128})\s*$`)

func douyinHomeAccount(page *rod.Page) *Account {
	found := &Account{}
	for i := 0; i < 10; i++ {
		account := douyinHomeAccountOnce(page)
		if account.ExternalID != nil {
			found.ExternalID = account.ExternalID
		}
		if account.Name != nil {
			found.Name = account.Name
		}
		found.Followers = account.Followers
		if found.ExternalID != nil && (found.Name != nil || i >= 4) {
			return found
		}
		time.Sleep(500 * time.Millisecond)
	}
	return found
}

func douyinHomeAccountOnce(page *rod.Page) *Account {
	var text strings.Builder
	for _, frame := range listFrames(page) {
		text.WriteString(evalText(frame, `() => document.body.innerText || ''`))
		text.WriteByte('\n')
	}
	return parseDouyinHomeAccount(text.String())
}

func logDouyinLoginAccountMetadata(page *rod.Page, account *Account) {
	if encoded, err := json.Marshal(account); err == nil {
		logInfo("[douyin] 登录账号元数据:", string(encoded))
	}
	if account != nil && account.Name != nil && strings.TrimSpace(*account.Name) != "" {
		return
	}
	type pageMetadata struct {
		URL         string   `json:"url"`
		Title       string   `json:"title"`
		MetaTitle   string   `json:"meta_title"`
		Description string   `json:"description"`
		AccountText []string `json:"account_text"`
	}
	var frames []pageMetadata
	for _, frame := range listFrames(page) {
		var metadata pageMetadata
		if evalJSON(frame, `() => {
  const meta = selector => document.querySelector(selector)?.content?.trim().slice(0, 200) || '';
  const lines = (document.body?.innerText || '').split(/\n+/).map(s => s.trim()).filter(Boolean);
  const matches = new Set();
  lines.forEach((line, i) => {
    if (/抖音号|账号名称|昵称|用户名/.test(line)) {
      for (let j = Math.max(0, i - 2); j <= Math.min(lines.length - 1, i + 2); j++) matches.add(j);
    }
  });
  return {
    url: location.href,
    title: document.title.slice(0, 200),
    meta_title: meta('meta[property="og:title"]'),
    description: meta('meta[name="description"]'),
    account_text: [...matches].sort((a, b) => a - b).slice(0, 30).map(i => lines[i].slice(0, 120))
  };
}`, &metadata) {
			frames = append(frames, metadata)
		}
	}
	if encoded, err := json.Marshal(frames); err == nil {
		logInfo("[douyin] 首页账号名称诊断:", string(encoded))
	}
}

func parseDouyinHomeAccount(text string) *Account {
	name, followers := parseDouyinAccount(text)
	account := &Account{Name: name, Followers: followers}
	if match := douyinAccountIDRe.FindStringSubmatch(text); match != nil {
		account.ExternalID = &match[1]
	}
	return account
}

func parseDouyinAccount(text string) (*string, *int64) {
	var name *string
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if m := douyinNameRe.FindStringSubmatch(line); m != nil {
			n := strings.TrimSpace(m[1])
			if n != "" {
				name = &n
				break
			}
		}
		if douyinNameLabelRe.MatchString(line) && i+1 < len(lines) {
			n := strings.TrimSpace(lines[i+1])
			if n != "" && !strings.HasPrefix(n, "抖音号") && !douyinNameLabelRe.MatchString(n) {
				name = &n
				break
			}
		}
	}
	if name == nil {
		for i, line := range lines {
			if !douyinAccountIDRe.MatchString(strings.TrimSpace(line)) || i == 0 {
				continue
			}
			candidate := strings.TrimSpace(lines[i-1])
			if candidate != "" && len([]rune(candidate)) <= 40 &&
				strings.Trim(candidate, "0123456789.,万亿") != "" &&
				!douyinNameLabelRe.MatchString(candidate) && !strings.HasPrefix(candidate, "抖音号") {
				name = &candidate
			}
			break
		}
	}
	var followers *int64
	if m := douyinFollowerRe.FindStringSubmatch(text); m != nil {
		followers = parseNumber(m[1])
	}
	return name, followers
}

func douyinVerificationPending(page *rod.Page) bool {
	return scraper.DetectSMSVerificationChoice(page) != nil ||
		scraper.DetectPhoneVerification(page, "douyin") != nil || onVerificationQRPage(page)
}

func waitDouyinMenu(page *rod.Page, seconds int) *rod.Page {
	found, _ := waitDouyinMenuOrQR(page, seconds, false)
	return found
}

func waitDouyinMenuOrQR(page *rod.Page, seconds int, stopAtQR bool) (*rod.Page, *rod.Element) {
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	for time.Now().Before(deadline) {
		if douyinVerificationPending(page) {
			return nil, nil
		}
		for _, fr := range listFrames(page) {
			var has bool
			if !evalJSON(fr, menuHasJS, &has, "内容管理") || !has {
				continue
			}
			if u := currentURL(fr); strings.Contains(u, "//creator.douyin.com/") &&
				(douyinCreatorContent(page) || douyinHomeAccountOnce(page).ExternalID != nil && findDouyinQR(page) == nil) {
				return fr, nil
			}
		}
		if stopAtQR {
			if qr := findDouyinQR(page); qr != nil {
				return nil, qr
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	return nil, nil
}

func douyinCreatorContent(page *rod.Page) bool {
	for _, fr := range listFrames(page) {
		var ok bool
		if evalJSON(fr, creatorContentJS, &ok) && ok {
			return true
		}
		var rows []rowRaw
		if evalJSON(fr, rowsJS, &rows) && len(rows) > 0 {
			return true
		}
	}
	return false
}

var douyinEmptyContentRe = regexp.MustCompile(`暂无(?:作品|视频|内容|数据|发布的作品)|还没有(?:(?:发布|上传|创作)(?:过)?(?:任何)?|任何)?(?:作品|视频|内容)|尚未(?:发布|上传)(?:过)?(?:作品|视频)|没有(?:发布|上传)(?:过)?(?:作品|视频)`)
var douyinContentPageRe = regexp.MustCompile(`作品管理|作品列表|全部作品|视频管理|我的作品`)
var douyinPublishDateRe = regexp.MustCompile(`20\d{2}[-/.年]\d{1,2}[-/.月]\d{1,2}`)

func douyinEmptyContentState(url, text string) bool {
	if !strings.Contains(url, "/content") && !douyinContentPageRe.MatchString(text) {
		return false
	}
	if douyinEmptyContentRe.MatchString(text) {
		return true
	}
	// 「没有更多作品」也会出现在有作品列表的末尾，需要排除带发布日期的列表。
	return strings.Contains(text, "没有更多作品") && !douyinPublishDateRe.MatchString(text)
}

func douyinEmptyContent(page *rod.Page) bool {
	for _, frame := range listFrames(page) {
		var state struct {
			URL  string `json:"url"`
			Text string `json:"text"`
		}
		if evalJSON(frame, `() => ({url: location.href, text: document.body?.innerText || ''})`, &state) &&
			douyinEmptyContentState(state.URL, state.Text) {
			return true
		}
	}
	return false
}

func findDouyinQR(page *rod.Page) *rod.Element {
	return findDouyinQuickQR(page, nil)
}

func findDouyinQuickQR(page *rod.Page, accept func(*rod.Element) bool) *rod.Element {
	for _, fr := range listFrames(page) {
		var matches []struct {
			Index int `json:"index"`
			Score int `json:"score"`
		}
		if !evalJSON(fr, qrJS, &matches) || len(matches) == 0 {
			continue
		}
		els, err := fr.Timeout(3 * time.Second).Elements("img, canvas")
		if err != nil {
			continue
		}
		for _, m := range matches {
			if m.Index >= len(els) {
				continue
			}
			el := els[m.Index]
			if vis, err := el.Visible(); err != nil || !vis {
				continue
			}
			if r, err := safeElementEval(el, qrValidJS); err != nil || r == nil || !r.Value.Bool() {
				continue
			}
			if accept != nil && !accept(el) {
				continue
			}
			return el
		}
	}
	return nil
}

func verificationPageSnippet(page *rod.Page) string {
	for _, fr := range listFrames(page) {
		if t := evalText(fr, `() => ((document.body && document.body.innerText) || '').replace(/\s+/g, ' ').trim().slice(0, 240)`); t != "" {
			return t
		}
	}
	return ""
}

func confirmDouyinSMSSubmission(page *rod.Page, statusPath string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		v := scraper.DetectPhoneVerification(page, "douyin")
		if v != nil && v.Step == "error" {
			return douyinVerificationFailure(page, statusPath, errf("页面提示验证码有误: %s", verificationPageSnippet(page)))
		}
		if v == nil && !onVerificationQRPage(page) {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return douyinVerificationFailure(page, statusPath, errf("验证码已提交，但页面仍显示身份验证: %s", verificationPageSnippet(page)))
}

func onVerificationQRPage(page *rod.Page) bool {
	for _, fr := range listFrames(page) {
		var ok bool
		if evalJSON(fr, verificationQRContextJS, &ok) && ok {
			return true
		}
	}
	return false
}

// captureVerificationQR 抓取二次校验（手机刷脸验证）页面上的二维码，通过 verification.qr_code 推送给前端。
func captureVerificationQR(page *rod.Page, session *PendingLogin) bool {
	qr := findDouyinQuickQR(page, func(el *rod.Element) bool {
		r, err := safeElementEval(el, qrTopmostJS)
		return err == nil && r != nil && r.Value.Bool()
	})
	if qr == nil {
		return false
	}
	if r, err := safeElementEval(qr, qrReadyJS); err != nil || r == nil || !r.Value.Bool() {
		return false
	}
	bin, err := scraper.SafeElementScreenshot(qr, proto.PageCaptureScreenshotFormatPng, 0)
	if err != nil || len(bin) == 0 {
		return false
	}
	session.SetVerification(&scraper.LoginVerification{Method: "qr", Step: "scan", QRCode: QRDataURL(bin)})
	return true
}

func refreshDouyinVerificationQR(page *rod.Page, session *PendingLogin) error {
	status := session.Status("douyin", false)
	verification := status.Verification
	if status.Stage != scraper.LoginStageVerification || verification == nil || verification.Method != "qr" || verification.Step != "scan" || !onVerificationQRPage(page) {
		return errf("二次验证二维码页面已切换")
	}
	if !douyinClickQRRefresh(page) {
		return errf("二次验证二维码页面没有可点击的刷新控件")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !onVerificationQRPage(page) {
			return errf("二次验证二维码页面已切换")
		}
		if captureVerificationQR(page, session) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errf("刷新后二次验证二维码截图失败")
}

func douyinQRExpired(page *rod.Page) bool {
	for _, fr := range listFrames(page) {
		var exp bool
		if evalJSON(fr, qrExpiredJS, &exp) && exp {
			return true
		}
	}
	return false
}

func douyinClickQRRefresh(page *rod.Page) bool {
	for _, fr := range listFrames(page) {
		button, err := fr.Timeout(3 * time.Second).ElementByJS(&rod.EvalOptions{JS: qrRefreshJS})
		if err == nil && button.Timeout(3*time.Second).Click(proto.InputMouseButtonLeft, 1) == nil {
			return true
		}
	}
	return false
}

func refreshDouyinQR(page *rod.Page, session *PendingLogin) error {
	return updateDouyinQR(page, session, false)
}

func updateDouyinQR(page *rod.Page, session *PendingLogin, force bool) error {
	if douyinVerificationPending(page) {
		return errf("当前处于身份验证阶段，不能刷新登录二维码")
	}
	// 扫码后二维码会消失，此时应等待验证或登录完成，而不是继续刷新二维码。
	if findDouyinQR(page) == nil {
		return errf("未找到可见的登录二维码")
	}
	before, _, _ := session.QR()
	if force || douyinQRExpired(page) {
		if !douyinClickQRRefresh(page) {
			if !force {
				return errf("二维码已过期，但未找到可点击的刷新按钮")
			}
			logInfo("[douyin] 页面没有二维码刷新按钮，重新打开登录页")
			if err := page.Timeout(45 * time.Second).Navigate(douyinHome); err != nil {
				return errf("重新打开登录页失败: %v", err)
			}
		} else {
			logInfo("[douyin] 已真实点击二维码刷新按钮")
			time.Sleep(2 * time.Second)
		}
	}
	var qr *rod.Element
	for i := 0; i < 20; i++ {
		qr = findDouyinQR(page)
		if qr != nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if qr == nil {
		return errf("刷新后未找到有效二维码")
	}
	for i := 0; i < 6; i++ {
		if !douyinQRExpired(page) {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if douyinQRExpired(page) {
		return errf("二维码过期遮罩仍未消失")
	}
	if r, err := safeElementEval(qr, qrReadyJS); err != nil || r == nil || !r.Value.Bool() {
		return errf("二维码尚未渲染完成")
	}
	if r, err := safeElementEval(qr, qrCoveredJS); err == nil && r != nil && r.Value.Bool() {
		return errf("二维码仍被失效遮罩覆盖")
	}
	bin, err := scraper.SafeElementScreenshot(qr, proto.PageCaptureScreenshotFormatPng, 0)
	if err != nil || len(bin) == 0 {
		return errf("登录二维码截图失败: %v", err)
	}
	image := QRDataURL(bin)
	if force && image == before {
		return errf("点击刷新后二维码未变化，未返回旧码")
	}
	_, path, msg := session.QR()
	if err := os.WriteFile(path, bin, 0o644); err != nil {
		return err
	}
	session.UpdateQR(image, msg)
	return nil
}

func douyinDiagnostic(page *rod.Page) string {
	type diag struct {
		URL           string `json:"url"`
		Text          string `json:"text"`
		Images        int    `json:"images"`
		Canvases      int    `json:"canvases"`
		Frames        int    `json:"frames"`
		CandidateRows int    `json:"candidate_rows"`
	}
	var parts []string
	for _, fr := range listFrames(page) {
		var d diag
		if !evalJSON(fr, `() => ({url: location.href, text: (document.body?.innerText || '').slice(0, 180), images: document.querySelectorAll('img').length, canvases: document.querySelectorAll('canvas').length, frames: document.querySelectorAll('iframe').length})`, &d) {
			parts = append(parts, `{"unavailable": true}`)
			continue
		}
		var rows []rowRaw
		if evalJSON(fr, rowsJS, &rows) {
			d.CandidateRows = len(rows)
		}
		if b, err := json.Marshal(d); err == nil {
			parts = append(parts, string(b))
		}
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// Report only DOM shape and React property names; never include titles, IDs, or login state.
const douyinListDiagnosticJS = `() => {
  const cards = [...document.querySelectorAll('div[class*="video-card-new-"], article[class*="creator-work-card-"]')];
  const dated = [...document.querySelectorAll('[class*="info-time-"]')];
  const datedSample = dated.slice(0, 8).map(el => {
    const ancestors = [];
    for (let node = el, depth = 0; node && depth < 7; node = node.parentElement, depth++) {
      ancestors.push({tag: node.tagName, class_name: String(node.className).slice(0, 160),
        children: node.children.length, react: Object.keys(node).filter(k => k.startsWith('__react')).map(k => k.split('$')[0])});
    }
    return ancestors;
  });
  const sample = cards.slice(0, 8).map(card => {
    const keys = new Set();
    let fiber = false, props = false;
    for (let el = card, level = 0; el && level < 2; el = el.parentElement, level++) {
      for (const name of Object.keys(el)) {
        if (!name.startsWith('__reactFiber$') && !name.startsWith('__reactProps$')) continue;
        fiber ||= name.startsWith('__reactFiber$');
        props ||= name.startsWith('__reactProps$');
        const root = name.startsWith('__reactFiber$') ?
          (el[name].memoizedProps || el[name].pendingProps) : el[name];
        const queue = [{value: root, depth: 0}], seen = new Set();
        while (queue.length && seen.size < 180 && keys.size < 16) {
          const {value, depth} = queue.shift();
          if (!value || typeof value !== 'object' || seen.has(value)) continue;
          seen.add(value);
          for (const [key, child] of Object.entries(value)) {
            if (/id|aweme|item|video|create|publish/i.test(key)) keys.add(key.slice(0, 40));
            if (depth < 3 && child && typeof child === 'object' &&
                !['stateNode', 'return', '_owner', '_store'].includes(key))
              queue.push({value: child, depth: depth + 1});
          }
        }
      }
    }
    return {fiber, props, keys: [...keys]};
  });
  const text = document.body?.innerText || '';
  return {path: location.pathname, cards: cards.length,
    dated_cards: cards.filter(c => c.querySelector('[class*="info-time-"], [class*="creator-work-card__publish-"]')).length,
    data_id_nodes: document.querySelectorAll('[data-video-id], [data-aweme-id], [data-awemeid]').length,
    loading: /加载中/.test(text), ended: /没有更多(?:作品|视频|内容)|已经到底了|已加载全部|没有更多了/.test(text),
    sample, dated_sample: datedSample};
}`

func douyinListDiagnostic(page *rod.Page) string {
	var parts []string
	for _, fr := range listFrames(page) {
		var diagnostic json.RawMessage
		if evalJSON(fr, douyinListDiagnosticJS, &diagnostic) && len(diagnostic) > 0 {
			parts = append(parts, string(diagnostic))
		}
	}
	return "[" + strings.Join(parts, ",") + "]"
}

type douyinScrollState struct {
	Moved    bool `json:"moved"`
	AtBottom bool `json:"at_bottom"`
	Ended    bool `json:"ended"`
	Total    int  `json:"total"`
	Cards    int  `json:"cards"`
}

var ErrIncompleteList = errors.New("抖音作品列表采集不完整")

func collectDouyinList(page *rod.Page) ([]*Video, error) {
	return collectDouyinListUntil(page, time.Now().Add(8*time.Minute), 450*time.Millisecond, 8*time.Second)
}

func collectDouyinListUntil(page *rod.Page, deadline time.Time, interval, idleTimeout time.Duration) ([]*Video, error) {
	videos := []*Video{}
	index := map[string]int{}
	idIndex := map[string]int{}
	lastProgress := time.Now()
	maxCards := 0
	missingIDHints := []string{}
	merge := func(rows []rowRaw) {
		for _, row := range rows {
			video := parseRow(row)
			if video.VideoID == "" && len(missingIDHints) < 5 {
				missingIDHints = append(missingIDHints, fmt.Sprintf("title=%t links=%d lines=%d", video.Title != "", len(row.Links), len(row.Lines)))
			}
			key := video.Title + "\x00" + video.PublishTime + "\x00" + row.RowKey
			idx, found := 0, false
			if video.VideoID != "" {
				idx, found = idIndex[video.VideoID]
			}
			if !found {
				if candidate, ok := index[key]; ok && (video.VideoID == "" || videos[candidate].VideoID == "") {
					idx, found = candidate, true
				}
			}
			if found {
				dst := videos[idx]
				if dst.VideoID == "" && video.VideoID != "" {
					dst.VideoID = video.VideoID
					idIndex[video.VideoID] = idx
				}
				if dst.Views == nil {
					dst.Views = video.Views
				}
				if dst.Likes == nil {
					dst.Likes = video.Likes
				}
				if dst.Comments == nil {
					dst.Comments = video.Comments
				}
				if dst.Shares == nil {
					dst.Shares = video.Shares
				}
				if dst.Favorites == nil {
					dst.Favorites = video.Favorites
				}
			} else {
				index[key] = len(videos)
				if video.VideoID != "" {
					idIndex[video.VideoID] = len(videos)
				}
				videos = append(videos, video)
			}
		}
	}
	frames := listFrames(page)
	for _, fr := range frames {
		var rows []rowRaw
		if evalJSON(fr, rowsJS, &rows) {
			merge(rows)
		}
	}
	for time.Now().Before(deadline) {
		moved, atBottom, ended, expected, visibleCards := false, true, false, 0, 0
		readable := false
		frames = listFrames(page)
		for _, fr := range frames {
			var state douyinScrollState
			if evalJSON(fr, douyinScrollJS, &state) {
				readable = true
				moved = moved || state.Moved
				atBottom = atBottom && state.AtBottom
				ended = ended || state.Ended
				visibleCards += state.Cards
				if state.Total > expected {
					expected = state.Total
				}
			}
		}
		if !readable {
			return nil, fmt.Errorf("%w: 页面已失效，无法确认采集完整", ErrIncompleteList)
		}
		if visibleCards > maxCards {
			maxCards = visibleCards
		}
		before := len(videos)
		for _, fr := range frames {
			var rows []rowRaw
			if evalJSON(fr, rowsJS, &rows) {
				merge(rows)
			}
		}
		if moved || len(videos) > before {
			lastProgress = time.Now()
		}
		if ended && atBottom && !moved {
			if maxCards > 0 && len(videos) < maxCards {
				return nil, fmt.Errorf("%w: 页面有 %d 个作品卡片，已采集 %d 条；为避免快照缺失，已取消保存", ErrIncompleteList, maxCards, len(videos))
			}
			if maxCards == 0 && expected > 0 && len(videos) != expected {
				return nil, fmt.Errorf("%w: 页面显示 %d 条，已采集 %d 条；为避免快照缺失，已取消保存", ErrIncompleteList, expected, len(videos))
			}
			missingIDs := 0
			for _, video := range videos {
				if video.VideoID == "" {
					missingIDs++
				}
			}
			if missingIDs > 0 {
				return nil, fmt.Errorf("%w: 共 %d 条，其中 %d 条未识别视频 ID (%s)；为避免快照缺失，已取消保存", ErrIncompleteList, len(videos), missingIDs, strings.Join(missingIDHints, "; "))
			}
			return videos, nil
		}
		time.Sleep(interval)
		if atBottom && !moved && time.Since(lastProgress) >= idleTimeout {
			return nil, fmt.Errorf("%w: 停在 %d 条，未看到加载结束提示；为避免覆盖快照，已取消保存", ErrIncompleteList, len(videos))
		}
	}
	return nil, fmt.Errorf("%w: 采集超时，仅加载 %d 条；为避免覆盖快照，已取消保存", ErrIncompleteList, len(videos))
}

// DouyinOptions 抖音抓取参数。
type DouyinOptions struct {
	CookiePath  string
	ProfileDir  string
	Headless    bool
	ProxyServer string
	QRPath      string
	StatusPath  string
	NoWaitScan  bool
	LoginOnly   bool
	Cancel      <-chan struct{}
}

func douyinLoginResult() *Result {
	return &Result{Platform: "douyin", FetchedAt: nowStr(), Videos: []*Video{}, Message: "登录成功"}
}

func pendingDouyinVerification(page *rod.Page, b *rod.Browser, opts DouyinOptions, handedOff *bool, closeBrowser func()) (*Result, error) {
	session := newPendingLogin("", opts.QRPath, "身份验证中，请完成验证")
	session.SetStage(scraper.LoginStageVerification, "")
	WriteStatus(opts.StatusPath, "douyin", true, "等待完成身份验证")
	*handedOff = true
	go keepDouyinLoginAlive(page, b, opts, session, closeBrowser)
	if !opts.NoWaitScan {
		<-session.Done()
		status := session.Status("douyin", true)
		if status.Result != nil {
			return status.Result, nil
		}
		return nil, errf("身份验证未完成: %s", status.Message)
	}
	return &Result{Platform: "douyin", FetchedAt: nowStr(), LoginRequired: true,
		Message: "请完成身份验证；验证成功后浏览器会保存登录状态并继续处理", Session: session}, nil
}

// ScrapeDouyin 从抖音创作者中心可见页面采集视频数据；仅使用浏览器可见 DOM。
func ScrapeDouyin(opts DouyinOptions) (res *Result, err error) {
	WriteStatus(opts.StatusPath, "douyin", false, "正在检测登录状态")
	if opts.QRPath != "" {
		_ = os.Remove(opts.QRPath)
	}
	defer func() {
		if err != nil {
			if opts.QRPath != "" {
				_ = os.Remove(opts.QRPath)
			}
			WriteStatus(opts.StatusPath, "douyin", false, "抓取失败: "+err.Error())
		}
	}()

	state, err := loadState(opts.CookiePath)
	if err != nil {
		return nil, err
	}
	select {
	case <-opts.Cancel:
		return nil, errf("登录连接已断开")
	case <-scraper.BrowserServiceDone():
		return nil, errf("浏览器服务正在关闭")
	default:
	}
	profileHasState := scraper.PrepareProfile(opts.ProfileDir)
	browserOpts := scraper.BrowserOptions{Headless: opts.Headless, UserDataDir: opts.ProfileDir}
	if opts.ProxyServer != "" {
		browserOpts.Args = []string{"proxy-server=" + opts.ProxyServer}
	}
	b, err := launchBrowser(browserOpts)
	if err != nil {
		return nil, errf("浏览器启动失败: %v（配置目录 %s 可能被其他浏览器进程占用；可用 videoscraper cleanup 清理残留进程后重试）", err, opts.ProfileDir)
	}
	closeBrowser := scraper.CloseBrowserOnCancel(b, opts.Cancel)
	handedOff := false
	defer func() {
		if !handedOff {
			closeBrowser()
		}
	}()

	if profileHasState {
		logInfo("[douyin] 使用持久化浏览器配置:", opts.ProfileDir)
	} else {
		if cookies := state.ToRodCookies(); len(cookies) > 0 {
			if err := b.SetCookies(cookies); err != nil {
				return nil, err
			}
		}
		t0 := time.Now()
		ApplyStorage(b, state)
		logInfo("[douyin] localStorage 恢复耗时:", time.Since(t0).Round(time.Millisecond))
	}

	page, err := b.Page(proto.TargetCreateTarget{})
	if err != nil {
		return nil, err
	}
	if opts.Headless {
		if err := page.SetViewport(&proto.EmulationSetDeviceMetricsOverride{
			Width: 1440, Height: 900, DeviceScaleFactor: 1, Mobile: false,
		}); err != nil {
			return nil, errf("设置抖音浏览器视口失败: %v", err)
		}
	}
	if err := page.Timeout(60 * time.Second).Navigate(douyinHome); err != nil {
		return nil, err
	}
	t1 := time.Now()
	found, qr := waitDouyinMenuOrQR(page, 20, true)
	logInfo("[douyin] 登录页面识别耗时:", time.Since(t1).Round(time.Millisecond))
	if found == nil && qr == nil && !douyinVerificationPending(page) && profileHasState {
		logInfo("[douyin] 首屏未检测到创作者菜单，刷新后重试一次")
		if e := page.Timeout(45 * time.Second).Navigate(douyinHome); e == nil {
			found, qr = waitDouyinMenuOrQR(page, 20, true)
			logInfo("[douyin] 刷新后页面检测:", found != nil || qr != nil)
		}
	}
	if found == nil {
		if douyinVerificationPending(page) {
			return pendingDouyinVerification(page, b, opts, &handedOff, closeBrowser)
		}
		for i := 0; i < 30 && qr == nil; i++ {
			if douyinVerificationPending(page) {
				return pendingDouyinVerification(page, b, opts, &handedOff, closeBrowser)
			}
			qr = findDouyinQR(page)
			if qr == nil {
				time.Sleep(300 * time.Millisecond)
			}
		}
		if douyinVerificationPending(page) {
			return pendingDouyinVerification(page, b, opts, &handedOff, closeBrowser)
		}
		if qr == nil {
			return nil, errf("未找到创作者专属内容，无法确认已登录，且未找到可见的登录二维码；DOM 诊断: %s", douyinDiagnostic(page))
		}
		if opts.QRPath == "" {
			return nil, errf("未确认创作者登录，页面存在二维码，请指定 qr_path 保存截图后人工扫码")
		}
		ready := false
		for i := 0; i < 20; i++ {
			if current := findDouyinQR(page); current != nil {
				qr = current
			}
			if r, err := safeElementEval(qr, qrReadyJS); err == nil && r != nil && r.Value.Bool() {
				ready = true
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if douyinVerificationPending(page) {
			return pendingDouyinVerification(page, b, opts, &handedOff, closeBrowser)
		}
		if !ready {
			return nil, errf("登录二维码图片未加载或画布为空，无法截图")
		}
		if dir := filepath.Dir(opts.QRPath); dir != "" {
			_ = os.MkdirAll(dir, 0o755)
		}
		bin, err := scraper.SafeElementScreenshot(qr, proto.PageCaptureScreenshotFormatPng, 0)
		if err != nil || len(bin) == 0 {
			return nil, errf("登录二维码截图未生成，无法等待扫码")
		}
		if err := os.WriteFile(opts.QRPath, bin, 0o644); err != nil {
			return nil, err
		}
		if douyinVerificationPending(page) {
			_ = os.Remove(opts.QRPath)
			return pendingDouyinVerification(page, b, opts, &handedOff, closeBrowser)
		}
		if opts.NoWaitScan {
			session := newPendingLogin(QRDataURL(bin), opts.QRPath, "请扫描当前二维码，浏览器正在等待扫码")
			WriteStatus(opts.StatusPath, "douyin", true, "等待扫码登录")
			logInfo("[douyin] 已返回二维码，浏览器保持运行等待扫码，最长", loginWaitDuration())
			handedOff = true
			go keepDouyinLoginAlive(page, b, opts, session, closeBrowser)
			message := "请扫描当前二维码；扫码成功后浏览器会自动保存登录状态并继续采集数据"
			if opts.LoginOnly {
				message = "请扫描当前二维码；扫码成功后浏览器会自动保存登录状态"
			}
			return &Result{Platform: "douyin", FetchedAt: nowStr(), LoginRequired: true,
				QRImage: QRDataURL(bin), QRPath: opts.QRPath, Message: message, Session: session}, nil
		}
		WriteStatus(opts.StatusPath, "douyin", true, "等待扫码登录")
		logInfo("登录二维码已保存，请人工扫码；最多等待 2 分钟。")
		found = waitDouyinMenu(page, 120)
		if found == nil {
			if douyinVerificationPending(page) {
				_ = os.Remove(opts.QRPath)
				return pendingDouyinVerification(page, b, opts, &handedOff, closeBrowser)
			}
			return nil, errf("等待扫码登录超时，未确认已进入创作者首页")
		}
		if e := SaveState(b, opts.CookiePath); e != nil {
			logErr("保存 cookie 失败: " + e.Error())
		}
		_ = os.Remove(opts.QRPath)
		WriteStatus(opts.StatusPath, "douyin", false, "登录成功")
	}
	if opts.LoginOnly {
		WriteStatus(opts.StatusPath, "douyin", false, "登录成功")
		account := douyinHomeAccount(page)
		logDouyinLoginAccountMetadata(page, account)
		if account.ExternalID == nil {
			return nil, errf("未能从抖音首页识别抖音号ID")
		}
		result := douyinLoginResult()
		result.Account = account
		return result, nil
	}
	return collectDouyin(page, b, opts)
}

func collectDouyin(page *rod.Page, b *rod.Browser, opts DouyinOptions) (*Result, error) {
	account := douyinHomeAccount(page)
	clicked := false
	for _, fr := range listFrames(page) {
		var ok bool
		if evalJSON(fr, menuClickJS, &ok, "内容管理") && ok {
			clicked = true
			break
		}
	}
	if !clicked {
		return nil, errf("未能点击「内容管理」菜单")
	}
	contentDeadline := time.Now().Add(5 * time.Second)
	emptyContent := false
	for time.Now().Before(contentDeadline) {
		rowsReady := false
		for _, fr := range listFrames(page) {
			var rows []rowRaw
			if evalJSON(fr, rowsJS, &rows) && len(rows) > 0 {
				rowsReady = true
				break
			}
		}
		if rowsReady {
			break
		}
		if douyinEmptyContent(page) {
			emptyContent = true
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	t2 := time.Now()
	videos := []*Video{}
	if !emptyContent {
		var err error
		videos, err = collectDouyinList(page)
		if err != nil {
			diagnostic := douyinListDiagnostic(page)
			logInfo("[douyin] 作品列表失败页面:", diagnostic)
			if path := os.Getenv("DOUYIN_DEBUG_HTML"); path != "" {
				if html, htmlErr := page.HTML(); htmlErr == nil {
					if writeErr := os.WriteFile(path, []byte(html), 0o600); writeErr != nil {
						logErr("[douyin] 写入调试 HTML 失败:", writeErr)
					}
				} else {
					logErr("[douyin] 获取调试 HTML 失败:", htmlErr)
				}
			}
			if path := os.Getenv("DOUYIN_DEBUG_SCREENSHOT"); path != "" {
				if image, screenshotErr := page.Timeout(8*time.Second).Screenshot(false, &proto.PageCaptureScreenshot{Format: proto.PageCaptureScreenshotFormatPng}); screenshotErr == nil {
					if writeErr := os.WriteFile(path, image, 0o600); writeErr != nil {
						logErr("[douyin] 写入调试截图失败:", writeErr)
					} else {
						logInfo("[douyin] 调试截图已保存:", path)
					}
				} else {
					logErr("[douyin] 调试截图失败:", screenshotErr)
				}
			}
			return nil, fmt.Errorf("%w；列表诊断: %s", err, diagnostic)
		}
	}
	logInfo("[douyin] 列表采集耗时:", time.Since(t2).Round(time.Millisecond), "条数:", len(videos))
	if len(videos) == 0 && !emptyContent && !douyinEmptyContent(page) {
		return nil, errf("无法可靠识别视频列表及标题/发布时间，不会输出 0 条伪成功；DOM 诊断: %s", douyinDiagnostic(page))
	}
	if e := SaveState(b, opts.CookiePath); e != nil {
		logErr("保存 cookie 失败: " + e.Error())
	}
	WriteStatus(opts.StatusPath, "douyin", false, "抓取完成")
	return &Result{Platform: "douyin", Account: account,
		FetchedAt: nowStr(), VideoCount: len(videos), Videos: videos}, nil
}
