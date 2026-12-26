package browser_test

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"

	browser "github.com/malivvan/browser"
)

func captchaPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, color.RGBA{R: 200, G: 40, B: 20, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCaptchaImagesCaptureDataURLSelectorAndHTTP(t *testing.T) {
	ctx := t.Context()
	pngBytes := captchaPNG(t)
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
	page := newMountedPage(t, `<!doctype html><html><body style="margin:0">
<img id="cap" class="captcha-img" style="width:120px;height:40px;display:block" src="`+dataURL+`">
<img id="other" style="width:60px;height:30px;display:block;margin-top:8px" src="`+dataURL+`">
</body></html>`)
	images, err := page.CaptchaImages(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 1 {
		t.Fatalf("auto-detected images = %d, want the captcha-hinted image only", len(images))
	}
	if images[0].MIMEType != "image/png" || images[0].BoxWidth <= 0 || images[0].Height <= 0 {
		t.Errorf("image metadata = %+v", images[0])
	}
	decoded, _ := base64.StdEncoding.DecodeString(images[0].Base64)
	if !bytes.Equal(decoded, pngBytes) {
		t.Error("data URL image bytes were not preserved")
	}
	chosen, err := page.CaptchaImages(ctx, "#other")
	if err != nil {
		t.Fatal(err)
	}
	if len(chosen) != 1 || chosen[0].BoxWidth >= images[0].BoxWidth {
		t.Fatalf("selector capture = %+v", chosen)
	}

	// A captcha image served over HTTP is fetched through the browser
	// transport, so a normal <img src> captcha is captured too.
	served := captchaPNG(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(served)
	}))
	defer server.Close()
	page2 := newMountedPage(t, `<!doctype html><html><body style="margin:0">
<img class="captcha-img" style="width:120px;height:40px;display:block" src="`+server.URL+`/captcha.png">
<input name="captcha">
</body></html>`)
	httpImages, err := page2.CaptchaImages(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(httpImages) != 1 {
		t.Fatalf("HTTP captcha images = %d, want 1", len(httpImages))
	}
	httpDecoded, _ := base64.StdEncoding.DecodeString(httpImages[0].Base64)
	if !bytes.Equal(httpDecoded, served) {
		t.Error("HTTP captcha image bytes did not match the served image")
	}
}

func TestCaptchaImagesEmptyPageReturnsNothing(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, `<!doctype html><html><body><p>plain text only</p></body></html>`)
	images, err := page.CaptchaImages(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 0 {
		t.Fatalf("plain page returned images: %+v", images)
	}
	var _ = browser.CaptchaImage{}
}
