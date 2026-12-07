package main

import (
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/Strugglingtt/MediaPlatforms-Kit/scraper"
	"github.com/Strugglingtt/MediaPlatforms-Kit/scraper/douyin"
	"github.com/Strugglingtt/MediaPlatforms-Kit/scraper/wechat"
)

func main() {
	configDir, err := os.UserConfigDir()
	if err != nil {
		log.Fatal(err)
	}

	platforms := []struct {
		name string
		new  func(scraper.Config) scraper.Scraper
	}{
		{"douyin", douyin.New},
		{"wechat", wechat.New},
	}

	var wg sync.WaitGroup
	for _, platform := range platforms {
		wg.Add(1)
		go func(name string, newScraper func(scraper.Config) scraper.Scraper) {
			defer wg.Done()
			dir := filepath.Join(configDir, "MediaPlatforms-Kit", name)
			cfg := scraper.Config{
				CookiePath: filepath.Join(dir, "cookies.json"),
				ProfileDir: filepath.Join(dir, "profile"),
				QRPath:     filepath.Join(dir, "login.png"),
				StatusPath: filepath.Join(dir, "status.json"),
				Headless:   false,
			}
			log.Printf("[%s] 正在打开浏览器", name)
			result, err := newScraper(cfg).Scrape()
			if err != nil {
				log.Printf("[%s] 采集失败: %v", name, err)
				return
			}
			if result.LoginRequired && result.Session != nil {
				log.Printf("[%s] 请在浏览器中扫码；二维码图片: %s", name, result.QRPath)
				<-result.Session.Done()
				status := result.Session.Status(name, true)
				if status.Error != "" || status.Result == nil {
					log.Printf("[%s] 登录/采集未完成: %s (%s)", name, status.Message, status.Error)
					return
				}
				result = status.Result
			}
			log.Printf("[%s] 采集成功，视频 %d 条", name, result.VideoCount)
			for i, video := range result.Videos {
				if i == 3 {
					break
				}
				log.Printf("[%s] %s (%s)", name, video.Title, video.PublishTime)
			}
		}(platform.name, platform.new)
	}
	wg.Wait()
}
