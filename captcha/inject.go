package captcha

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// InjectionTarget is the minimal page surface injection needs.
type InjectionTarget interface {
	Evaluate(ctx context.Context, source string) (string, error)
	Reload(ctx context.Context) error
	AddCookieHeader(ctx context.Context, cookie string) error
	PointerClick(ctx context.Context, x, y float64) error
}

// InjectToken writes a solved token into the challenge's response field,
// dispatches input+change events and invokes the page's registered callback
// when one is present and safe. It returns false when no response field exists.
func InjectToken(ctx context.Context, target InjectionTarget, typ ChallengeType, token string) (bool, error) {
	return InjectTokenWithSelector(ctx, target, typ, token, "")
}

// InjectTokenWithSelector is InjectToken with an optional explicit answer-field
// selector (used for arbitrary image/vision captchas); when it matches, it is
// tried before the built-in selectors.
func InjectTokenWithSelector(ctx context.Context, target InjectionTarget, typ ChallengeType, token string, selector string) (bool, error) {
	if target == nil {
		return false, errors.New("captcha injection target is unavailable")
	}
	selectors := tokenFieldSelectorsWith(typ, selector)
	encodedSelectors, _ := json.Marshal(selectors)
	encodedToken, _ := json.Marshal(token)
	script := `(() => {
		const selectors = ` + string(encodedSelectors) + `;
		const token = ` + string(encodedToken) + `;
		const fields = [];
		for (const sel of selectors) {
			for (const el of document.querySelectorAll(sel)) fields.push(el);
		}
		if (fields.length === 0) {
			const active = document.activeElement;
			if (active && (active.tagName === 'INPUT' || active.tagName === 'TEXTAREA')) fields.push(active);
		}
		if (fields.length === 0) return 'missing';
		for (const field of fields) {
			field.value = token;
			field.innerHTML = token;
			field.dispatchEvent(new Event('input', {bubbles: true}));
			field.dispatchEvent(new Event('change', {bubbles: true}));
		}
		// Invoke a data-callback function by name only when it is a plain
		// identifier resolving to a function on window.
		const container = document.querySelector('[data-callback], .cf-turnstile, #g-recaptcha, [data-sitekey]');
		const cb = container && container.getAttribute('data-callback');
		if (cb && /^[A-Za-z_$][A-Za-z0-9_$]*$/.test(cb) && typeof window[cb] === 'function') {
			try { window[cb](token); } catch (_) {}
		}
		// reCAPTCHA (explicit/implicit rendering): replay the widget's own
		// success callbacks when the page registered them without a
		// data-callback attribute. Bounded walk of the grecaptcha client
		// store; every collected callback is handed the token.
		try {
			const clients = window.___grecaptcha_cfg && window.___grecaptcha_cfg.clients;
			if (clients) {
				const found = [];
				const visit = (node, depth) => {
					if (!node || typeof node !== 'object' || found.length >= 16 || depth > 8) return;
					for (const key of Object.keys(node)) {
						if (key === 'callback' && typeof node[key] === 'function') { found.push(node[key]); continue; }
						const value = node[key];
						if (value && typeof value === 'object') visit(value, depth + 1);
					}
				};
				for (const id of Object.keys(clients)) visit(clients[id], 0);
				for (const callback of found) { try { callback(token); } catch (_) {} }
			}
		} catch (_) {}
		return 'injected';
	})()`
	result, err := target.Evaluate(ctx, script)
	if err != nil {
		return false, err
	}
	result = strings.TrimSpace(result)
	if result == "injected" || strings.Contains(result, "injected") {
		return true, nil
	}
	if result == "missing" {
		return false, nil
	}
	// Some drivers return the JSON-encoded string.
	if strings.Contains(result, "missing") {
		return false, nil
	}
	return result != "", nil
}

func tokenFieldSelectorsWith(typ ChallengeType, selector string) []string {
	var selectors []string
	if trimmed := strings.TrimSpace(selector); trimmed != "" {
		selectors = append(selectors, trimmed)
	}
	return append(selectors, tokenFieldSelectors(typ)...)
}

func tokenFieldSelectors(typ ChallengeType) []string {
	switch typ {
	case TypeTurnstile:
		return []string{`input[name="cf-turnstile-response"]`, `textarea[name="cf-turnstile-response"]`, `[name="cf-turnstile-response"]`}
	case TypeHcaptcha:
		return []string{`textarea[name="h-captcha-response"]`, `input[name="h-captcha-response"]`, `[name="h-captcha-response"]`}
	case TypeRecaptchaV2, TypeRecaptchaV3:
		return []string{`textarea[name="g-recaptcha-response"]`, `#g-recaptcha-response`, `.g-recaptcha-response`}
	case TypeImageToText, TypeVision:
		return []string{
			`[data-captcha-input]`, `input[name*="captcha"]`, `input[id*="captcha"]`,
			`textarea[name*="captcha"]`, `input[name*="code"]`, `input[id*="code"]`,
			`input[placeholder*="captcha"]`, `input[placeholder*="code"]`,
			`textarea[name*="code"]`, `.captcha input[type="text"]`, `form input[type="text"]`,
		}
	default:
		return []string{
			`textarea[name="g-recaptcha-response"]`, `#g-recaptcha-response`,
			`textarea[name="h-captcha-response"]`, `input[name="cf-turnstile-response"]`,
			`.g-recaptcha-response`,
		}
	}
}

// InjectCookie adds the provider's cookie to the page's jar and reloads the
// page so a cookie challenge (AWS WAF, DataDome) can resume.
func InjectCookie(ctx context.Context, target InjectionTarget, cookieHeader string) error {
	if target == nil {
		return errors.New("captcha injection target is unavailable")
	}
	cookieHeader = strings.TrimSpace(cookieHeader)
	if cookieHeader == "" {
		return errors.New("captcha provider returned no cookie")
	}
	if err := target.AddCookieHeader(ctx, cookieHeader); err != nil {
		return fmt.Errorf("add captcha cookie: %w", err)
	}
	return target.Reload(ctx)
}

// InjectPointer drives a pointer gesture through intermediate points for
// slider/click/rotation challenges. It clicks at each coordinate in order.
func InjectPointer(ctx context.Context, target InjectionTarget, points [][2]float64) error {
	if target == nil {
		return errors.New("captcha injection target is unavailable")
	}
	if len(points) == 0 {
		return errors.New("no pointer points supplied")
	}
	for _, point := range points {
		if err := target.PointerClick(ctx, point[0], point[1]); err != nil {
			return err
		}
	}
	return nil
}

// NeedsCookie reports whether a challenge type is solved by a cookie.
func NeedsCookie(t ChallengeType) bool {
	return t == TypeAwsWAF || t == TypeDataDome
}
