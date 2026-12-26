package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"io"
	"net/http"
	"strings"
	"time"

	browser "github.com/malivvan/browser/bindings"
)

// CaptchaImage is one captured captcha image (or canvas/region) from the page,
// ready for an image-solving captcha provider.
type CaptchaImage struct {
	Base64    string  `json:"base64"`
	MIMEType  string  `json:"mimeType"`
	Src       string  `json:"src,omitempty"`
	Width     float64 `json:"width"`
	Height    float64 `json:"height"`
	BoxX      float64 `json:"boxX"`
	BoxY      float64 `json:"boxY"`
	BoxWidth  float64 `json:"boxWidth"`
	BoxHeight float64 `json:"boxHeight"`
}

type captchaImageCandidate struct {
	Tag           string  `json:"tag"`
	Src           string  `json:"src"`
	DataURL       string  `json:"dataUrl"`
	NaturalWidth  float64 `json:"naturalWidth"`
	NaturalHeight float64 `json:"naturalHeight"`
	X             float64 `json:"x"`
	Y             float64 `json:"y"`
	Width         float64 `json:"width"`
	Height        float64 `json:"height"`
}

const (
	maxCaptchaImages      = 16
	maxCaptchaImageBytes  = 8 << 20
	captchaImageFetchTime = 10 * time.Second
)

// CaptchaImages captures the captcha image(s) on the current page for solving.
// With an empty selector it prefers a captcha-hinted image/canvas (id, class,
// alt, name, src or aria-label mentioning captcha/verify/challenge/code) and
// falls back to the largest visible image/canvas so an unusual image captcha is
// still reachable. Each image is taken from a data URL, fetched through the
// browser transport, or cropped from the rendered viewport when cross-origin
// pixels cannot be read. It never re-navigates or mutates the page.
func (p *Page) CaptchaImages(ctx context.Context, selector string) ([]CaptchaImage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() ([]CaptchaImage, error) {
		tab, err := p.tabLocked()
		if err != nil {
			return nil, err
		}
		encodedSelector, _ := json.Marshal(strings.TrimSpace(selector))
		script := `(() => {
			const selector = ` + string(encodedSelector) + `;
			const hints = /(captcha|securimage|kaptcha|verify[^a-z]*(image|code)|challenge[^a-z]*image|image[^a-z]*code|security[^a-z]*code)/i;
			const visible = (el) => {
				const r = el.getBoundingClientRect();
				return r.width >= 16 && r.height >= 12 && r.right > 0 && r.bottom > 0;
			};
			const pick = (root) => {
				if (!root) return null;
				const tag = (root.tagName || '').toUpperCase();
				if (tag === 'IMG' || tag === 'CANVAS') return root;
				return root.querySelector ? root.querySelector('img,canvas') : null;
			};
			let roots = [];
			if (selector) {
				roots = [...document.querySelectorAll(selector)].map(pick).filter(Boolean);
			} else {
				const all = [...document.querySelectorAll('img,canvas')].filter(visible);
				const hinted = all.filter((el) => hints.test([
					el.id || '', el.className || '', el.getAttribute('alt') || '',
					el.getAttribute('name') || '', el.getAttribute('src') || '',
					el.getAttribute('aria-label') || ''
				].join(' ')));
				if (hinted.length > 0) {
					roots = hinted;
				} else if (all.length > 0) {
					all.sort((a, b) => {
						const ra = a.getBoundingClientRect();
						const rb = b.getBoundingClientRect();
						return rb.width * rb.height - ra.width * ra.height;
					});
					roots = [all[0]];
				}
			}
			const seen = new Set();
			const unique = roots.filter((el) => {
				if (!el || seen.has(el)) return false;
				seen.add(el);
				return true;
			}).slice(0, ` + fmt.Sprintf("%d", maxCaptchaImages) + `);
			return JSON.stringify(unique.map((el) => {
				const r = el.getBoundingClientRect();
				const tag = (el.tagName || '').toLowerCase();
				let src = '';
				if (tag === 'img') src = el.currentSrc || el.src || '';
				let dataUrl = '';
				if (tag === 'canvas') {
					try { dataUrl = el.toDataURL('image/png'); } catch (_) {}
				} else if (tag === 'img') {
					try {
						const w = el.naturalWidth || Math.max(1, Math.round(r.width));
						const h = el.naturalHeight || Math.max(1, Math.round(r.height));
						const c = document.createElement('canvas');
						c.width = w; c.height = h;
						c.getContext('2d').drawImage(el, 0, 0);
						dataUrl = c.toDataURL('image/png');
					} catch (_) {}
				}
				return {
					tag, src, dataUrl,
					naturalWidth: el.naturalWidth || el.width || 0,
					naturalHeight: el.naturalHeight || el.height || 0,
					x: r.x, y: r.y, width: r.width, height: r.height
				};
			}));
		})()`
		raw, err := browser.Unwrap(tab.EvalBounded(ctx, script, scriptMillis))
		if err != nil {
			return nil, err
		}
		var candidates []captchaImageCandidate
		if err := json.Unmarshal([]byte(raw), &candidates); err != nil {
			return nil, fmt.Errorf("captcha image probe: %w", err)
		}
		var out []CaptchaImage
		var fallbackPNG []byte
		for _, candidate := range candidates {
			if candidate.Width <= 0 || candidate.Height <= 0 {
				continue
			}
			imageData, mime, src := p.captchaCandidateBytesLocked(ctx, tab, candidate, &fallbackPNG)
			if len(imageData) == 0 {
				continue
			}
			width, height := candidate.NaturalWidth, candidate.NaturalHeight
			if width <= 0 || height <= 0 {
				width, height = candidate.Width, candidate.Height
			}
			out = append(out, CaptchaImage{
				Base64:    base64.StdEncoding.EncodeToString(imageData),
				MIMEType:  mime,
				Src:       src,
				Width:     width,
				Height:    height,
				BoxX:      candidate.X,
				BoxY:      candidate.Y,
				BoxWidth:  candidate.Width,
				BoxHeight: candidate.Height,
			})
		}
		return out, nil
	})
}

func (p *Page) captchaCandidateBytesLocked(ctx context.Context, tab browser.Tab, candidate captchaImageCandidate, cachedPNG *[]byte) ([]byte, string, string) {
	// Prefer the image's own data (original bytes) when it is already a data URL.
	for _, raw := range []string{candidate.Src, candidate.DataURL} {
		if strings.HasPrefix(raw, "data:image/") {
			if decoded, mime, ok := decodeImageDataURL(raw); ok {
				return decoded, mime, ""
			}
		}
	}
	// A same-origin rendered image yields a PNG data URL from the canvas.
	if strings.HasPrefix(candidate.DataURL, "data:image/") {
		if decoded, mime, ok := decodeImageDataURL(candidate.DataURL); ok {
			return decoded, mime, candidate.Src
		}
	}
	// A captcha image served over HTTP is fetched through the browser transport
	// (the network policy still applies).
	if strings.HasPrefix(candidate.Src, "http://") || strings.HasPrefix(candidate.Src, "https://") {
		if fetched, mime := p.fetchCaptchaImageLocked(ctx, candidate.Src); len(fetched) > 0 {
			return fetched, mime, candidate.Src
		}
	}
	// Cross-origin pixels cannot be read; crop the rendered viewport instead.
	if len(*cachedPNG) == 0 {
		data, err := browser.Unwrap(tab.Screenshot(ctx, browser.ScreenshotRequest{
			Width: viewportWidth, Height: viewportHeight, Format: browser.ScreenshotFormatPng(),
		}))
		if err == nil {
			*cachedPNG = data
		}
	}
	if len(*cachedPNG) > 0 {
		if cropped, err := cropCaptchaPNG(*cachedPNG, candidate.X, candidate.Y, candidate.Width, candidate.Height); err == nil {
			return cropped, "image/png", candidate.Src
		}
	}
	return nil, "", ""
}

func decodeImageDataURL(raw string) ([]byte, string, bool) {
	header, payload, ok := strings.Cut(raw, ",")
	if !ok {
		return nil, "", false
	}
	mime := "image/png"
	if strings.HasPrefix(header, "data:") {
		spec := strings.TrimPrefix(header, "data:")
		if idx := strings.Index(spec, ";"); idx >= 0 {
			spec = spec[:idx]
		}
		if strings.TrimSpace(spec) != "" {
			mime = strings.TrimSpace(spec)
		}
	}
	if strings.Contains(header, ";base64") {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload))
		if err != nil {
			return nil, "", false
		}
		return decoded, mime, true
	}
	// Non-base64 data URLs are rare for images; treat the payload as base64
	// only when the header advertised it, so an undecodable payload fails.
	return nil, "", false
}

func (p *Page) fetchCaptchaImageLocked(ctx context.Context, rawURL string) ([]byte, string) {
	transport, err := p.m.transportFor(p.profile)
	if err != nil {
		return nil, ""
	}
	reqCtx, cancel := context.WithTimeout(ctx, captchaImageFetchTime)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, ""
	}
	client := &http.Client{Transport: transport, Timeout: captchaImageFetchTime}
	resp, err := client.Do(req)
	if err != nil {
		return nil, ""
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCaptchaImageBytes+1))
	if err != nil || len(body) > maxCaptchaImageBytes {
		return nil, ""
	}
	mime := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	if mime == "" || !strings.HasPrefix(mime, "image/") {
		mime = http.DetectContentType(body)
	}
	if !strings.HasPrefix(mime, "image/") {
		return nil, ""
	}
	return body, mime
}

func cropCaptchaPNG(pngData []byte, x, y, width, height float64) ([]byte, error) {
	img, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		return nil, err
	}
	bounds := img.Bounds()
	scaleX := float64(bounds.Dx()) / float64(viewportWidth)
	scaleY := float64(bounds.Dy()) / float64(viewportHeight)
	rect := image.Rect(
		int(x*scaleX), int(y*scaleY),
		int((x+width)*scaleX), int((y+height)*scaleY),
	).Intersect(bounds)
	if rect.Empty() {
		return nil, fmt.Errorf("captcha region is outside the viewport")
	}
	cropped := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	draw.Draw(cropped, cropped.Bounds(), img, rect.Min, draw.Src)
	var out bytes.Buffer
	if err := png.Encode(&out, cropped); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
