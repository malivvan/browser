package captcha

import (
	"context"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

// Probe is the side-effect-free view of a page the detector inspects.
type Probe interface {
	OuterHTML(ctx context.Context) (string, error)
	PageText(ctx context.Context) (string, error)
	AxNames(ctx context.Context) ([]string, error)
	LastStatus(ctx context.Context) int
}

var (
	iframeChallenge  = regexp.MustCompile(`(?i)(iframe[^>]+src=["'][^"']*(recaptcha|hcaptcha|challenges\.cloudflare\.com|turnstile|awswaf|datadome|geetest))|(recaptcha|hcaptcha|cf-turnstile|turnstile|awswaf|datadome|geetest)`)
	captchaImageHint = regexp.MustCompile(`(?i)(captcha|securimage|kaptcha|verify[^a-z]*(image|code)|challenge[^a-z]*image|image[^a-z]*code)`)
	captchaInputHint = regexp.MustCompile(`(?i)(captcha|verification[^a-z]*code|image[^a-z]*code|enter[^a-z]*code|security[^a-z]*code)`)
	selectorMarkers  = []struct {
		needle string
		typ    ChallengeType
		weight float64
	}{
		{"#g-recaptcha", TypeRecaptchaV2, 0.6},
		{".g-recaptcha", TypeRecaptchaV2, 0.6},
		{"[data-sitekey]", TypeRecaptchaV2, 0.2},
		{".cf-turnstile", TypeTurnstile, 0.7},
		{"cf-turnstile-response", TypeTurnstile, 0.7},
		{"h-captcha", TypeHcaptcha, 0.7},
		{"hcaptcha.com", TypeHcaptcha, 0.7},
		{"challenges.cloudflare.com", TypeTurnstile, 0.7},
		{"awswaf", TypeAwsWAF, 0.6},
		{"aws-waf-token", TypeAwsWAF, 0.7},
		{"datadome", TypeDataDome, 0.6},
		{"geetest", TypeGeeTest, 0.6},
		{"g-recaptcha-response", TypeRecaptchaV2, 0.6},
	}
	textMarkers = []struct {
		needle string
		typ    ChallengeType
		weight float64
	}{
		{"verify you are human", TypeTurnstile, 0.5},
		{"are you a robot", TypeRecaptchaV2, 0.5},
		{"i'm not a robot", TypeRecaptchaV2, 0.5},
		{"checking your browser", TypeTurnstile, 0.4},
		{"access denied", TypeAwsWAF, 0.3},
		{"browser check", TypeDataDome, 0.4},
		{"select all images", TypeVision, 0.6},
		{"select all squares", TypeVision, 0.6},
		{"click on the", TypeVision, 0.5},
		{"click the", TypeVision, 0.45},
		{"rotate the image", TypeVision, 0.55},
		{"drag the slider", TypeVision, 0.55},
		{"slide to verify", TypeVision, 0.55},
		{"type the characters", TypeImageToText, 0.55},
		{"enter the characters", TypeImageToText, 0.55},
		{"type the code", TypeImageToText, 0.5},
		{"enter the code", TypeImageToText, 0.5},
		{"copy the characters", TypeImageToText, 0.55},
		{"captcha image", TypeImageToText, 0.5},
	}
)

// DetectDOM inspects page HTML for challenge markers.
func DetectDOM(pageHTML string) ChallengeInfo {
	info := ChallengeInfo{}
	if strings.TrimSpace(pageHTML) == "" {
		return info
	}
	scores := map[ChallengeType]float64{}
	evidence := map[ChallengeType][]string{}
	add := func(t ChallengeType, weight float64, why string) {
		if t == "" || weight <= 0 {
			return
		}
		scores[t] += weight
		evidence[t] = append(evidence[t], why)
	}
	lower := strings.ToLower(pageHTML)
	// Raw-text markers catch configuration scripts and challenge tokens.
	for _, marker := range []struct {
		needle string
		typ    ChallengeType
		weight float64
	}{
		{"grecaptcha.execute", TypeRecaptchaV3, 0.7},
		{"recaptcha/api.js?render=", TypeRecaptchaV3, 0.7},
		{"recaptcha", TypeRecaptchaV2, 0.45},
		{"hcaptcha.com", TypeHcaptcha, 0.7},
		{"hcaptcha", TypeHcaptcha, 0.45},
		{"challenges.cloudflare.com", TypeTurnstile, 0.7},
		{"cf-turnstile", TypeTurnstile, 0.5},
		{"awswaf", TypeAwsWAF, 0.6},
		{"aws-waf-token", TypeAwsWAF, 0.7},
		{"datadome", TypeDataDome, 0.6},
		{"geetest", TypeGeeTest, 0.6},
		{"fd_captcha", TypeImageToText, 0.4},
		{"image captcha", TypeImageToText, 0.4},
		{"select all images", TypeVision, 0.6},
		{"select all squares", TypeVision, 0.6},
		{"click on the", TypeVision, 0.5},
		{"click the", TypeVision, 0.45},
		{"rotate the image", TypeVision, 0.55},
		{"drag the slider", TypeVision, 0.55},
		{"slide to verify", TypeVision, 0.55},
		{"type the characters", TypeImageToText, 0.55},
		{"enter the characters", TypeImageToText, 0.55},
		{"type the code", TypeImageToText, 0.5},
		{"enter the code", TypeImageToText, 0.5},
		{"copy the characters", TypeImageToText, 0.55},
	} {
		if strings.Contains(lower, marker.needle) {
			add(marker.typ, marker.weight, "dom:"+marker.needle)
		}
	}
	// Element attributes catch the widget containers and image captchas.
	hasCaptchaImage := false
	hasCaptchaInput := false
	if doc, err := html.Parse(strings.NewReader(pageHTML)); err == nil {
		var walk func(*html.Node)
		walk = func(n *html.Node) {
			if n == nil {
				return
			}
			if n.Type == html.ElementNode {
				attrs := map[string]string{}
				for _, a := range n.Attr {
					attrs[strings.ToLower(a.Key)] = strings.ToLower(a.Val)
				}
				id := attrs["id"]
				class := attrs["class"]
				name := attrs["name"]
				src := attrs["src"]
				switch {
				case strings.Contains(id, "g-recaptcha"):
					add(TypeRecaptchaV2, 0.7, "dom:#"+id)
				case strings.Contains(class, "g-recaptcha"):
					add(TypeRecaptchaV2, 0.7, "dom:class=g-recaptcha")
				case strings.Contains(name, "g-recaptcha-response"):
					add(TypeRecaptchaV2, 0.6, "dom:name=g-recaptcha-response")
				case strings.Contains(id, "h-captcha") || strings.Contains(class, "h-captcha") || strings.Contains(name, "h-captcha-response"):
					add(TypeHcaptcha, 0.7, "dom:hcaptcha")
				case strings.Contains(class, "cf-turnstile") || strings.Contains(name, "cf-turnstile-response"):
					add(TypeTurnstile, 0.7, "dom:turnstile")
				case strings.Contains(id, "geetest") || strings.Contains(class, "geetest"):
					add(TypeGeeTest, 0.6, "dom:geetest")
				}
				if n.Data == "img" || n.Data == "canvas" {
					hintSource := strings.Join([]string{id, class, attrs["alt"], name, src, attrs["aria-label"]}, " ")
					if captchaImageHint.MatchString(hintSource) {
						hasCaptchaImage = true
						add(TypeImageToText, 0.65, "dom:"+n.Data+"-captcha")
					}
				}
				if n.Data == "input" || n.Data == "textarea" {
					hintSource := strings.Join([]string{id, class, name, attrs["placeholder"], attrs["aria-label"]}, " ")
					if captchaInputHint.MatchString(hintSource) {
						hasCaptchaInput = true
						add(TypeImageToText, 0.35, "dom:captcha-input")
					}
				}
				if src != "" {
					lowerSrc := strings.ToLower(src)
					switch {
					case strings.Contains(lowerSrc, "recaptcha"):
						add(TypeRecaptchaV2, 0.6, "iframe/script:"+lowerSrc)
					case strings.Contains(lowerSrc, "hcaptcha"):
						add(TypeHcaptcha, 0.6, "iframe/script:"+lowerSrc)
					case strings.Contains(lowerSrc, "cloudflare") || strings.Contains(lowerSrc, "turnstile"):
						add(TypeTurnstile, 0.6, "iframe/script:"+lowerSrc)
					case strings.Contains(lowerSrc, "awswaf"):
						add(TypeAwsWAF, 0.6, "iframe/script:"+lowerSrc)
					case strings.Contains(lowerSrc, "datadome"):
						add(TypeDataDome, 0.6, "iframe/script:"+lowerSrc)
					case strings.Contains(lowerSrc, "geetest"):
						add(TypeGeeTest, 0.6, "iframe/script:"+lowerSrc)
					}
				}
				if _, ok := attrs["data-sitekey"]; ok {
					if _, hasRecaptcha := scores[TypeRecaptchaV2]; hasRecaptcha {
						add(TypeRecaptchaV2, 0.2, "dom:data-sitekey")
					}
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
		walk(doc)
	}
	if hasCaptchaImage && hasCaptchaInput {
		add(TypeImageToText, 0.35, "dom:captcha-image-and-input")
	}
	if hasCaptchaImage {
		if _, hasVision := scores[TypeVision]; hasVision {
			add(TypeVision, 0.2, "dom:vision-puzzle-image")
		}
	}
	bestType := ChallengeType("")
	bestScore := 0.0
	for t, score := range scores {
		if score > bestScore || (score == bestScore && string(t) < string(bestType)) {
			bestType, bestScore = t, score
		}
	}
	if bestScore > 0 {
		info.Type = bestType
		info.Detected = true
		info.Confidence = minFloat(bestScore, 1.0)
		info.Evidence = evidence[bestType]
	}
	return info
}

// DetectText inspects page text and accessibility names for challenge markers.
func DetectText(pageText string, axNames []string) ChallengeInfo {
	info := ChallengeInfo{}
	lowerText := strings.ToLower(pageText)
	joinedNames := strings.ToLower(strings.Join(axNames, " "))
	scores := map[ChallengeType]float64{}
	evidence := map[ChallengeType][]string{}
	add := func(t ChallengeType, weight float64, why string) {
		scores[t] += weight
		evidence[t] = append(evidence[t], why)
	}
	for _, marker := range textMarkers {
		if strings.Contains(lowerText, marker.needle) || strings.Contains(joinedNames, marker.needle) {
			add(marker.typ, marker.weight, "text:"+marker.needle)
		}
	}
	for _, name := range axNames {
		lowerName := strings.ToLower(strings.TrimSpace(name))
		if lowerName == "" {
			continue
		}
		if strings.Contains(lowerName, "i'm not a robot") || strings.Contains(lowerName, "verify") {
			if strings.Contains(joinedNames, "turnstile") || strings.Contains(joinedNames, "cloudflare") {
				add(TypeTurnstile, 0.4, "ax:"+name)
			} else {
				add(TypeRecaptchaV2, 0.4, "ax:"+name)
			}
		}
	}
	bestType := ChallengeType("")
	bestScore := 0.0
	for t, score := range scores {
		if score > bestScore {
			bestType, bestScore = t, score
		}
	}
	if bestScore > 0 {
		info.Type = bestType
		info.Detected = true
		info.Confidence = minFloat(bestScore, 1.0)
		info.Evidence = evidence[bestType]
	}
	return info
}

// DetectNetwork inspects a response status and body for challenge markers.
func DetectNetwork(status int, body string) ChallengeInfo {
	info := ChallengeInfo{}
	if status != 403 && status != 429 {
		return info
	}
	lower := strings.ToLower(body)
	typ := ChallengeType("")
	evidence := []string{}
	switch {
	case strings.Contains(lower, "aws-waf-token") || strings.Contains(lower, "awswaf") || strings.Contains(lower, "challenge.js"):
		typ = TypeAwsWAF
		evidence = append(evidence, "network:aws-waf")
	case strings.Contains(lower, "datadome"):
		typ = TypeDataDome
		evidence = append(evidence, "network:datadome")
	case strings.Contains(lower, "cf-chl") || strings.Contains(lower, "just a moment") || strings.Contains(lower, "cloudflare"):
		typ = TypeTurnstile
		evidence = append(evidence, "network:cloudflare")
	case strings.Contains(lower, "recaptcha"):
		typ = TypeRecaptchaV2
		evidence = append(evidence, "network:recaptcha")
	case strings.Contains(lower, "hcaptcha"):
		typ = TypeHcaptcha
		evidence = append(evidence, "network:hcaptcha")
	case strings.Contains(lower, "captcha") || strings.Contains(lower, "challenge"):
		typ = TypeImageToText
		evidence = append(evidence, "network:generic-challenge")
	}
	if typ == "" {
		return info
	}
	return ChallengeInfo{
		Type:       typ,
		Detected:   true,
		Confidence: 0.6,
		Evidence:   evidence,
	}
}

// Detect combines the DOM, text/accessibility and network probes. It never
// clicks or solves anything.
func Detect(ctx context.Context, probe Probe) (ChallengeInfo, error) {
	if probe == nil {
		return ChallengeInfo{}, nil
	}
	html, err := probe.OuterHTML(ctx)
	if err != nil {
		return ChallengeInfo{}, err
	}
	dom := DetectDOM(html)
	text, _ := probe.PageText(ctx)
	names, _ := probe.AxNames(ctx)
	textInfo := DetectText(text, names)
	netInfo := DetectNetwork(probe.LastStatus(ctx), text+" "+html)
	combined := mergeDetected(dom, textInfo, netInfo)
	if strings.Contains(strings.ToLower(html), "grecaptcha.execute") && combined.Type == TypeRecaptchaV2 {
		combined.Type = TypeRecaptchaV3
	}
	return combined, nil
}

func mergeDetected(infos ...ChallengeInfo) ChallengeInfo {
	out := ChallengeInfo{}
	scores := map[ChallengeType]float64{}
	ev := map[ChallengeType][]string{}
	for _, info := range infos {
		if !info.Detected {
			continue
		}
		scores[info.Type] += info.Confidence
		ev[info.Type] = append(ev[info.Type], info.Evidence...)
	}
	for t, score := range scores {
		if !out.Detected || score > out.Confidence || (t == TypeVision && out.Type == TypeImageToText && score >= out.Confidence*0.8) {
			out.Type = t
			out.Detected = true
			out.Confidence = minFloat(score, 1.0)
			out.Evidence = ev[t]
		}
	}
	return out
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
