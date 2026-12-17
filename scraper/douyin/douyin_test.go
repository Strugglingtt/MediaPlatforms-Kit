package douyin

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Strugglingtt/MediaPlatforms-Kit/scraper"
	"github.com/go-rod/rod/lib/proto"
)

func TestShouldAutoSelectDouyinSMS(t *testing.T) {
	valid := &scraper.LoginVerification{ID: "session-1", Method: "choice", Step: "select_sms", Action: "select_sms"}
	var retry douyinSMSChoiceRetry
	now := time.Now()
	if !retry.ready(valid, now) {
		t.Fatal("choice page should be selected automatically")
	}
	for i := 0; i < maxDouyinSMSChoiceAttempts; i++ {
		retry.attempted(now)
		if retry.ready(valid, now.Add(2*time.Second)) {
			t.Fatal("choice was retried before the interval")
		}
		now = now.Add(3 * time.Second)
		if got := retry.ready(valid, now); got != (i+1 < maxDouyinSMSChoiceAttempts) {
			t.Fatalf("attempt %d: ready = %v", i+1, got)
		}
	}
	for _, verification := range []*scraper.LoginVerification{
		nil,
		{ID: "session-1", Method: "sms", Step: "send"},
		{Method: "choice", Step: "select_sms", Action: "select_sms"},
	} {
		if retry.ready(verification, now) {
			t.Fatalf("unexpected auto-selection for %+v", verification)
		}
	}
	if retry.ready(&scraper.LoginVerification{ID: "session-2", Method: "choice", Step: "selected", Action: "select_sms"}, now) {
		t.Fatal("changing verification IDs must not reset the retry limit")
	}
	var fresh douyinSMSChoiceRetry
	if !fresh.ready(&scraper.LoginVerification{ID: "session-2", Method: "choice", Step: "selected", Action: "select_sms"}, now) {
		t.Fatal("new login must allow choice selection")
	}
}

func TestDouyinSMSChoiceReturnsAfterFirstClick(t *testing.T) {
	if scraper.FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	html := `<main id="choice"><h2>身份验证</h2><div>手机刷脸验证</div><div onclick="window.calls=(window.calls||0)+1; document.body.innerHTML=window.codePage; if(window.calls===1)setTimeout(()=>document.body.innerHTML=window.choicePage,300)">接收短信验证码</div><div>验证登录密码</div></main><script>window.choicePage=document.body.innerHTML;window.codePage='<h2>身份验证</h2><p>短信已发送至 138****1234</p><input placeholder="短信验证码" maxlength="6">'</script>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
		t.Fatal(err)
	}
	session := scraper.NewPendingLogin("", "", "等待验证")
	var retry douyinSMSChoiceRetry
	choice := scraper.DetectSMSVerificationChoice(page)
	if choice == nil {
		t.Fatal("choice page not detected")
	}
	session.SetVerification(choice)
	now := time.Now()
	if !retry.ready(choice, now) {
		t.Fatal("first selection blocked")
	}
	retry.attempted(now)
	if err := autoSelectDouyinSMS(page, choice); err != nil {
		t.Fatal(err)
	}
	session.CompleteVerification(scraper.VerificationCommand{VerificationID: choice.ID, Action: "select_sms"}, nil)
	time.Sleep(450 * time.Millisecond)
	choice = scraper.DetectSMSVerificationChoice(page)
	if choice == nil {
		t.Fatal("choice page did not return")
	}
	session.SetVerification(choice)
	if session.Status("douyin", false).Verification.Step != "selected" {
		t.Fatal("expected previously selected session")
	}
	if retry.ready(choice, now.Add(time.Second)) || !retry.ready(choice, now.Add(3*time.Second)) {
		t.Fatal("retry timing incorrect after returning to choice page")
	}
	retry.attempted(now.Add(3 * time.Second))
	if err := autoSelectDouyinSMS(page, choice); err != nil {
		t.Fatal(err)
	}
	sms := scraper.DetectPhoneVerification(page, "douyin")
	if sms == nil || sms.Step != "code" || retry.ready(sms, now.Add(6*time.Second)) {
		t.Fatalf("did not stop on code page: %+v", sms)
	}
	if got := scraper.EvalText(page, `() => String(window.calls||0)`); got != "2" {
		t.Fatalf("SMS row clicked %s times", got)
	}
}

func TestParseDouyinHomeAccount(t *testing.T) {
	account := parseDouyinHomeAccount("账号名称：测试号\n抖音号：dy_12345\n粉丝数：120")
	if account.Name == nil || *account.Name != "测试号" || account.ExternalID == nil || *account.ExternalID != "dy_12345" {
		t.Fatalf("unexpected account: %+v", account)
	}
	if account := parseDouyinHomeAccount("昵称：测试号\n粉丝数：120"); account.ExternalID != nil {
		t.Fatalf("unexpected external ID: %+v", account)
	}
	if account := parseDouyinHomeAccount("账号名称\n分行展示的账号\n抖音号：dy_12345"); account.Name == nil || *account.Name != "分行展示的账号" {
		t.Fatalf("name on next line was not captured: %+v", account)
	}
	account = parseDouyinHomeAccount("0\n🐮\n抖音号：40798530624\n这个人很懒，没有留下任何签名\n关注")
	if account.Name == nil || *account.Name != "🐮" || account.ExternalID == nil || *account.ExternalID != "40798530624" {
		t.Fatalf("name before Douyin ID was not captured: %+v", account)
	}
	if account := parseDouyinHomeAccount("0\n抖音号：40798530624"); account.Name != nil {
		t.Fatalf("numeric statistic was used as account name: %+v", account)
	}
}

func TestDouyinEmptyContentState(t *testing.T) {
	for _, test := range []struct {
		url, text string
		want      bool
	}{
		{"https://creator.douyin.com/creator-micro/content/manage", "作品管理\n暂无作品", true},
		{"https://creator.douyin.com/creator-micro/home", "作品管理\n还没有发布过作品", true},
		{"https://creator.douyin.com/creator-micro/content/manage", "内容管理\n还没有任何作品", true},
		{"https://creator.douyin.com/creator-micro/content/manage", "作品发布\n内容管理\n作品\n作品合集\n审核状态\n体裁\n发布日期\n最新发布\n导出数据\n没有更多作品", true},
		{"https://creator.douyin.com/creator-micro/content/manage", "作品管理\n视频标题\n2026-12-07\n没有更多作品", false},
		{"https://creator.douyin.com/creator-micro/home", "首页\n内容管理\n抖音号：40798530624", false},
		{"https://creator.douyin.com/creator-micro/home", "通知中心\n暂无数据", false},
		{"https://creator.douyin.com/creator-micro/content/manage", "作品管理\n加载中", false},
	} {
		if got := douyinEmptyContentState(test.url, test.text); got != test.want {
			t.Errorf("empty content for %q / %q = %v, want %v", test.url, test.text, got, test.want)
		}
	}
}

func TestDouyinRowsJSExtractsIDWithoutTitle(t *testing.T) {
	if scraper.FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	html := `<article><div>2026-12-07</div><div>播放</div><div>128</div><div>点赞</div><div>5</div></article><script>
const row=document.querySelector('article');
const empty={memoizedProps:{data:{create_time:Date.UTC(2026,11,7)/1000,aweme_id:7600000000000000001n.toString(),desc:''}}};
const titled={pendingProps:{data:{create_time:Date.UTC(2026,11,7)/1000,aweme_id:'7600000000000000002',desc:'另一个同日作品'}}};
empty.sibling=titled;
row['__reactFiber$fixture']={child:empty};
</script>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
		t.Fatal(err)
	}
	var rows []rowRaw
	if !evalJSON(page, rowsJS, &rows) || len(rows) != 1 {
		t.Fatalf("titleless row was not recognized: %+v", rows)
	}
	video := parseRow(rows[0])
	if video.VideoID != "7600000000000000001" || video.Title != "" {
		t.Fatalf("unexpected titleless video: %+v", video)
	}
}

func TestCollectDouyinListKeepsTitlelessVideos(t *testing.T) {
	if scraper.FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	fixture := `<div id="list" style="height:600px;overflow:auto"><section id="rows"></section><footer>没有更多作品</footer></div><script>
const rows=document.querySelector('#rows');
for(let i=1;i<=7;i++){
  const row=document.createElement('article');
  row.innerHTML='<div>2026-12-07</div><div>播放</div><div>128</div><div>点赞</div><div>5</div>';
  const fiber={memoizedProps:{data:{create_time:Date.UTC(2026,11,7)/1000,aweme_id:String(7600000000000000000n+BigInt(i)),desc:''}}};
  row['__reactFiber$fixture']={child:fiber}; rows.append(row);
}
</script>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(fixture)); err != nil {
		t.Fatal(err)
	}
	videos, err := collectDouyinListUntil(page, time.Now().Add(3*time.Second), 20*time.Millisecond, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(videos) != 7 {
		t.Fatalf("collected %d titleless videos, want 7", len(videos))
	}
	for _, video := range videos {
		if video.VideoID == "" || video.Title != "" {
			t.Fatalf("unexpected titleless video: %+v", video)
		}
	}
}

func TestCollectDouyinListRealCardStructure(t *testing.T) {
	if scraper.FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	fixture := `<div class="list-scroll-N8BqC1"><div id="cards"></div><div>没有更多作品</div></div><script>
const container=document.querySelector('#cards');
for(let i=0;i<24;i++){
  const title=i%5===0 ? '很长的作品文案'.repeat(140) : i%7===0 ? '' : '短文案'+i;
  const card=document.createElement('div');
  card.className='video-card-sfaSzz video-card-new-e033na video-card-v2-AelUxA';
  card.innerHTML='<div class="video-card-cover-QkeRHf" style="background-image:url(https://example.org/covers/'+i+'.webp?signature=one)"></div>'+
    '<div class="info-title-text-Zob9RV"></div><div class="info-time-tP3i_r">2026年12月07日 12:00</div>'+
    '<div class="metric-container-bHCadN">播放 100 点赞 5 评论 2 分享 1</div>';
  card.querySelector('[class*="info-title-text-"]').textContent=title;
  if(i===14) card.querySelector('[class*="info-title-text-"]').remove();
  card['__reactFiber$fixture']={memoizedProps:{data:{create_time:Date.UTC(2026,11,7,4)/1000,
    item_id:String(7600000000000000000n+BigInt(i)),desc:title}}};
  container.append(card);
}
</script>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(fixture)); err != nil {
		t.Fatal(err)
	}
	var rows []rowRaw
	if !evalJSON(page, rowsJS, &rows) || len(rows) != 24 {
		t.Fatalf("real card rows: got %d, want 24", len(rows))
	}
	if len(rows[0].Title) <= 900 || rows[7].Title != "" || rows[14].Title != "" || rows[0].RowKey == "" {
		t.Fatalf("long or titleless card lost: first=%d chars, eighth=%q, fifteenth=%q, key=%q", len(rows[0].Title), rows[7].Title, rows[14].Title, rows[0].RowKey)
	}
	videos, err := collectDouyinListUntil(page, time.Now().Add(5*time.Second), 20*time.Millisecond, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(videos) != 24 {
		t.Fatalf("collected %d cards, want 24", len(videos))
	}
	for i, video := range videos {
		if video.VideoID == "" {
			t.Fatalf("card %d has no ID", i)
		}
	}
}

func TestCollectDouyinListCreatorWorkCards(t *testing.T) {
	if scraper.FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	fixture := `<div class="manage-v2-content-tabs-test"><button>作品 (14)</button></div>` +
		`<div id="cards"></div><div>没有更多作品</div><script>
for(let i=0;i<14;i++) {
  const card=document.createElement('article');
  card.className='creator-work-card-test';
  card.innerHTML='<button class="creator-work-card__cover-test"><img src="https://example.org/'+i+'.webp"></button>'+
    '<button class="creator-work-card__title-test">相同标题</button>'+
    '<div class="creator-work-card__publish-test">2026年12月07日 12:00</div>'+
    '<div class="metric-container-test">播放 100 点赞 5</div>';
  card['__reactFiber$fixture']={memoizedProps:{data:{item_id:String(7600000000000000000n+BigInt(i)),
    create_time:Date.UTC(2026,11,7,4)/1000,desc:''}}};
  document.querySelector('#cards').append(card);
}
</script>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(fixture)); err != nil {
		t.Fatal(err)
	}
	videos, err := collectDouyinListUntil(page, time.Now().Add(5*time.Second), 20*time.Millisecond, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(videos) != 14 {
		t.Fatalf("collected %d creator cards, want 14", len(videos))
	}
	for i, video := range videos {
		if video.VideoID == "" {
			t.Fatalf("creator card %d has no ID", i)
		}
	}
}

func TestCollectDouyinListIgnoresDraftsInTabCount(t *testing.T) {
	if scraper.FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	fixture := `<div class="manage-v2-content-tabs-test"><button>作品 (11)</button></div>` +
		`<div id="cards"></div><div>没有更多作品</div><script>
for(let i=0;i<10;i++) {
  const card=document.createElement('div');
  card.className='video-card-new-fixture';
  card.dataset.videoId=String(7600000000000000000n+BigInt(i));
  card.innerHTML='<div class="info-title-text-fixture">作品标题</div>'+ 
    '<div class="info-time-fixture">2026年12月07日 12:00</div>'+ 
    '<div class="metric-container-fixture">播放 100 点赞 5</div>';
  document.querySelector('#cards').append(card);
}
</script>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(fixture)); err != nil {
		t.Fatal(err)
	}
	videos, err := collectDouyinListUntil(page, time.Now().Add(5*time.Second), 20*time.Millisecond, time.Second)
	if err != nil || len(videos) != 10 {
		t.Fatalf("draft-inclusive tab count must not reject 10 published cards: %d videos, error %v", len(videos), err)
	}
}

func TestCollectDouyinListRejectsUnparsedCards(t *testing.T) {
	if scraper.FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	fixture := `<div class="video-card-new-fixture" data-video-id="7600000000000000001">` +
		`<div class="info-time-fixture">2026年12月07日 12:00</div><div class="metric-container-fixture">播放 100 点赞 5</div></div>` +
		`<div class="video-card-new-fixture" data-video-id="7600000000000000002">` +
		`<div class="info-time-fixture">2026年12月07日 12:00</div></div><div>没有更多作品</div>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(fixture)); err != nil {
		t.Fatal(err)
	}
	if videos, err := collectDouyinListUntil(page, time.Now().Add(3*time.Second), 20*time.Millisecond, time.Second); err == nil ||
		!strings.Contains(err.Error(), "页面有 2 个作品卡片，已采集 1 条") || len(videos) != 0 {
		t.Fatalf("unparsed card must not overwrite snapshot: %d videos, error %v", len(videos), err)
	}
}

func TestCollectDouyinListRejectsWrongWorkCount(t *testing.T) {
	if scraper.FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	fixture := `<div class="manage-v2-content-tabs-test"><button>作品 (330)</button></div>` +
		`<article data-video-id="7600000000000000001">标题<br>2026年12月07日 12:00<br>播放 100 点赞 5</article>` +
		`<div>没有更多作品</div>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(fixture)); err != nil {
		t.Fatal(err)
	}
	if videos, err := collectDouyinListUntil(page, time.Now().Add(3*time.Second), 20*time.Millisecond, time.Second); err == nil ||
		!strings.Contains(err.Error(), "页面显示 330 条，已采集 1 条") || len(videos) != 0 {
		t.Fatalf("incorrect work count saved: %d videos, error %v", len(videos), err)
	}
}

func TestDouyinCardScopedIDWithoutDescription(t *testing.T) {
	if scraper.FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	fixture := `<div id="cards"></div><div>没有更多作品</div><script>
for (let i=1;i<=2;i++) {
  const card=document.createElement('div');
  card.className='video-card-new-fixture';
  card.innerHTML='<div class="info-title-text-fixture">未填写标题</div>'+
    '<div class="info-time-fixture">2026年12月07日 12:00</div>'+
    '<div class="metric-container-fixture">播放 100 点赞 5</div>';
  card['__reactFiber$fixture']={memoizedProps:{data:{item_id:String(7600000000000000000n+BigInt(i)),
    create_time:Date.UTC(2026,11,7,4)/1000,desc:''}}};
  document.querySelector('#cards').append(card);
}
</script>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(fixture)); err != nil {
		t.Fatal(err)
	}
	var rows []rowRaw
	if !evalJSON(page, rowsJS, &rows) || len(rows) != 2 ||
		rows[0].VideoID != "7600000000000000001" || rows[1].VideoID != "7600000000000000002" {
		t.Fatalf("card-scoped IDs missing for empty descriptions: %+v", rows)
	}
	if diagnostic := douyinListDiagnostic(page); !strings.Contains(diagnostic, `"item_id"`) ||
		strings.Contains(diagnostic, "7600000000000000001") {
		t.Fatalf("diagnostic should show keys but not video IDs: %s", diagnostic)
	}
}

func TestCollectDouyinListRejectsCardsWithoutIDs(t *testing.T) {
	if scraper.FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	fixture := `<div class="video-card-sfaSzz video-card-new-e033na"><div class="video-card-cover-QkeRHf"></div>` +
		`<div class="info-time-tP3i_r">2026年12月07日 12:00</div><div class="metric-container-bHCadN">播放 100 点赞 5</div></div>` +
		`<div>没有更多作品</div>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(fixture)); err != nil {
		t.Fatal(err)
	}
	videos, err := collectDouyinListUntil(page, time.Now().Add(3*time.Second), 20*time.Millisecond, time.Second)
	if err == nil || !strings.Contains(err.Error(), "未识别视频 ID") || len(videos) != 0 {
		t.Fatalf("missing-ID cards must not overwrite snapshots: %d videos, error %v", len(videos), err)
	}
}

func TestCollectDouyinListLoadsAllBatches(t *testing.T) {
	if scraper.FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	fixture := `<style>#list{height:600px;overflow-y:auto}article{height:45px}</style><div id="list"><div id="items"></div><p id="end"></p></div><script>
const list=document.querySelector('#list'), items=document.querySelector('#items');
let count=0, loading=false;
function append(){
  for(let i=0;i<12 && count<330;i++){
    count++;
    let row=document.createElement('article');
    row.setAttribute('data-video-id', String(7000000000000000000n+BigInt(count)));
    row.innerHTML='视频标题'+count+'<br>2026-12-07 12:00<br>播放 100<br>点赞 5';
    items.append(row);
  }
  loading=false;
  if(count===330) document.querySelector('#end').innerText='没有更多作品';
}
append();append();append();
list.addEventListener('scroll',()=>{
  if(loading || count===330 || list.scrollTop+list.clientHeight<list.scrollHeight-90) return;
  loading=true; setTimeout(append,85);
});
</script>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(fixture)); err != nil {
		t.Fatal(err)
	}
	videos, err := collectDouyinListUntil(page, time.Now().Add(30*time.Second), 30*time.Millisecond, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(videos) != 330 || videos[329].VideoID == "" {
		t.Fatalf("collected %d videos, want 330", len(videos))
	}
}

func TestCollectDouyinListRejectsIncompleteList(t *testing.T) {
	if scraper.FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	fixture := `<article data-video-id="7000000000000000001">视频标题一<br>2026-12-07 12:00<br>播放 100<br>点赞 5</article>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(fixture)); err != nil {
		t.Fatal(err)
	}
	if videos, err := collectDouyinListUntil(page, time.Now().Add(3*time.Second), 30*time.Millisecond, 200*time.Millisecond); err == nil || len(videos) != 0 {
		t.Fatalf("incomplete list saved: %d videos, error %v", len(videos), err)
	}
}

func TestWaitDouyinMenuOrQRReturnsVisibleLoginQR(t *testing.T) {
	if scraper.FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	html := `<h2>扫码登录</h2><img alt="登录二维码" style="width:120px;height:120px" src="data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScL/nwAAAABJRU5ErkJggg==">`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	menu, qr := waitDouyinMenuOrQR(page, 20, true)
	if menu != nil || qr == nil || time.Since(started) > 5*time.Second {
		t.Fatalf("login QR detection took %s; menu=%v qr=%v", time.Since(started), menu != nil, qr != nil)
	}
}

func TestDouyinVerificationEntry(t *testing.T) {
	if scraper.FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true})
	if err != nil {
		t.Fatalf("launch browser: %v", err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, html string
		pending    bool
	}{
		{"choice password", `<h2>身份验证</h2><div><span>手机刷脸验证</span></div><div><span>接收短信验证码</span></div><div>验证登录密码</div>`, true},
		{"choice send", `<h2>身份验证</h2><div>手机刷脸验证</div><div>接收短信验证码</div><div>发送短信验证</div>`, true},
		{"two-option choice", `<h2>身份验证</h2><div>接收短信验证码</div><div>发送短信验证</div>`, true},
		{"double verification choice", `<h2>双重校验</h2><div>手机刷脸验证</div><div>接收验证码</div>`, true},
		{"hidden choice", `<h2>身份验证</h2><div>手机刷脸验证</div><div style="display:none">接收短信验证码</div><div>验证登录密码</div>`, true},
		{"sms", `<h2>身份验证</h2><p>验证码已发送至 138****1234</p><input placeholder="短信验证码" maxlength="6"><button>确认验证</button>`, true},
		{"verification qr", `<h2>身份验证</h2><p>手机刷脸验证</p><img alt="验证二维码" src="data:image/png;base64,iVBORw0KGgo=">`, true},
		{"verification qr refresh control", `<h2>身份验证</h2><p>手机刷脸验证</p><button>刷新二维码</button><img alt="验证二维码" src="data:image/png;base64,iVBORw0KGgo=">`, true},
		{"login qr", `<h2>扫码登录</h2><img alt="登录二维码" src="data:image/png;base64,iVBORw0KGgo=">`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(tc.html)); err != nil {
				t.Fatal(err)
			}
			if got := douyinVerificationPending(page); got != tc.pending {
				t.Fatalf("verification pending = %v, want %v", got, tc.pending)
			}
			if tc.pending {
				if strings.Contains(tc.name, "verification qr") {
					if got := douyinClickQRRefresh(page); got != strings.Contains(tc.name, "refresh control") {
						t.Fatalf("verification QR refresh clicked = %v", got)
					}
				}
				start := time.Now()
				if waitDouyinMenu(page, 2) != nil || time.Since(start) >= time.Second {
					t.Fatal("menu wait did not leave verification page promptly")
				}
				if err := refreshDouyinQR(page, nil); err == nil {
					t.Fatal("refreshed login QR on verification page")
				}
				if got := evalText(page, `() => document.body.innerText`); got == "" {
					t.Fatal("verification page disappeared")
				}
			}
		})
	}
}

func TestDouyinQRRefreshUsesTrustedClick(t *testing.T) {
	if scraper.FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	html := `<button onclick="window.trusted=event.isTrusted">刷新二维码</button>`
	if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
		t.Fatal(err)
	}
	if !douyinClickQRRefresh(page) {
		t.Fatal("refresh control was not clicked")
	}
	var trusted bool
	if !evalJSON(page, `() => window.trusted === true`, &trusted) || !trusted {
		t.Fatal("refresh control did not receive a trusted click")
	}
}

func TestDouyinVerificationQRRefresh(t *testing.T) {
	if scraper.FindChrome() == "" {
		t.Skip("Chrome is not installed")
	}
	browser, err := scraper.LaunchBrowser(scraper.BrowserOptions{Headless: true})
	if err != nil {
		t.Fatalf("launch browser: %v", err)
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		t.Fatal(err)
	}
	fixture := `<h2>身份验证</h2><div>手机刷脸验证，请扫描二维码<canvas width="120" height="120" aria-label="验证二维码"></canvas></div><script>
	const qr = document.querySelector('canvas');
	const ctx = qr.getContext('2d');
	ctx.fillStyle = 'black'; ctx.fillRect(0, 0, 120, 120);
	window.refreshCount = 0;
	</script>`
	load := func(html string) {
		t.Helper()
		if err := page.Navigate("data:text/html;charset=utf-8," + url.PathEscape(html)); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, html, wantError string
		wantClick             bool
	}{
		{"refresh", fixture + `<button onclick="refreshCount++; ctx.fillStyle = 'white'; ctx.fillRect(0, 0, 120, 120)">刷新二维码</button>`, "", true},
		{"no control", fixture, "没有可点击的刷新控件", false},
		{"stale verification", fixture + `<button onclick="refreshCount++">刷新二维码</button>`, "二次验证二维码页面已切换", false},
		{"switched to login QR", fixture + `<button onclick="refreshCount++">刷新二维码</button>`, "二次验证二维码页面已切换", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			load(tc.html)
			session := scraper.NewPendingLogin("", "", "等待验证")
			if !captureVerificationQR(page, session) {
				t.Fatal("initial verification QR not captured")
			}
			before := session.Status("douyin", false).Verification
			if before == nil || before.Method != "qr" || before.Step != "scan" || before.QRCode == "" {
				t.Fatalf("invalid verification state: %+v", before)
			}
			if !session.RequestQRRefresh() {
				t.Fatal("verification QR refresh request rejected")
			}
			<-session.QRRefreshRequests()
			if tc.name == "stale verification" {
				session.SetVerification(nil)
			}
			if tc.name == "switched to login QR" {
				load(`<h2>扫码登录</h2><button onclick="window.refreshCount++">刷新二维码</button><script>window.refreshCount = 0</script>`)
			}
			session.CompleteQRRefresh(refreshDouyinVerificationQR(page, session))
			err := <-session.QRRefreshResults()
			if tc.wantError == "" && err != nil || tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
				t.Fatalf("refresh error = %v, want %q", err, tc.wantError)
			}
			var clicks int
			if !evalJSON(page, `() => window.refreshCount`, &clicks) || (clicks > 0) != tc.wantClick {
				t.Fatalf("refresh clicks = %d, want click %v", clicks, tc.wantClick)
			}
			if tc.wantError == "" {
				after := session.Status("douyin", false).Verification
				if after == nil || after.QRCode == before.QRCode {
					t.Fatal("refresh did not update verification QR screenshot")
				}
			}
		})
	}
}

func TestConfigAndInvalidCookie(t *testing.T) {
	dir := t.TempDir()
	cookie := filepath.Join(dir, "invalid.json")
	if err := os.WriteFile(cookie, []byte("not json"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := scraper.Config{CookiePath: cookie, ProfileDir: filepath.Join(dir, "profile"), QRPath: filepath.Join(dir, "qr.png"), StatusPath: filepath.Join(dir, "status.json"), Headless: true}
	cfg.ProxyServer = "http://172.19.240.1:17890"
	c := New(cfg).(*client)
	login := c.options(true)
	if login.CookiePath != cfg.CookiePath || login.ProfileDir != cfg.ProfileDir || login.QRPath != cfg.QRPath || login.StatusPath != cfg.StatusPath || login.ProxyServer != cfg.ProxyServer || !login.Headless || !login.NoWaitScan || !login.LoginOnly {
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
