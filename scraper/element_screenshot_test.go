package scraper

import (
	"testing"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
)

func TestSafeElementScreenshotHandlesInvalidElement(t *testing.T) {
	for _, element := range []*rod.Element{nil, {}} {
		image, err := SafeElementScreenshot(element, proto.PageCaptureScreenshotFormatPng, 0)
		if err == nil || len(image) != 0 {
			t.Fatalf("invalid element screenshot = %d bytes, error = %v", len(image), err)
		}
	}
}
