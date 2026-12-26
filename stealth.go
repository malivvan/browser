package browser

import (
	"strconv"
	"strings"
)

// coherenceInitScript returns the page-coherence init script for a context
// User-Agent. An empty userAgent leaves the engine's own identity in place.
// The script is registered on every page context before any document script
// runs. The engine's JavaScript surface (navigator/window) is built for
// the neutral "tinybrowser" identity by default, and even when the context is
// given a Chrome User-Agent several automation tells remain: navigator.webdriver
// is true, navigator.plugins/mimeTypes are empty, window.chrome is absent and
// the Permissions API is missing. This script makes the JS surface agree with
// the UA the HTTP transport presents, so a site that checks for a real browser
// does not see a contradictory environment.
//
// Every patch is wrapped so a hostile page or a missing interface cannot throw
// out of the init script.
func coherenceInitScript(userAgent string) string {
	return strings.ReplaceAll(coherenceInitScriptTemplate, "__ANIMA_UA_QUOTED__", strconv.Quote(userAgent))
}

const coherenceInitScriptTemplate = `(() => {
  try {
    const define = (obj, prop, desc) => {
      try {
        Object.defineProperty(obj, prop, Object.assign({ configurable: true }, desc));
      } catch (_) {}
    };
    const nav = globalThis.navigator;
    if (!nav) return;
    const proto = Object.getPrototypeOf(nav) || nav;
    const wantUA = __ANIMA_UA_QUOTED__;
    const actualUA = String(nav.userAgent || '');
    const ua = wantUA && wantUA !== actualUA ? wantUA : actualUA;
    const chromeLike = /Chrome\//.test(ua);
    const worker = typeof importScripts === 'function' && typeof document === 'undefined';

    // navigator must agree with the identity the HTTP transport presents:
    // sites compare navigator.userAgent against the User-Agent header and the
    // claimed browser family; a mismatch (or the engine's own name) is a tell.
    if (wantUA && wantUA !== actualUA) {
      define(proto, 'userAgent', { get() { return wantUA; }, enumerable: true });
      define(proto, 'appVersion', { get() { return wantUA.replace(/^Mozilla\//, ''); }, enumerable: true });
      if (chromeLike) {
        define(proto, 'vendor', { get() { return 'Google Inc.'; }, enumerable: true });
      }
    }

    // navigator.webdriver must not be true: sites treat it as an automation flag.
    define(proto, 'webdriver', { get() { return false; }, enumerable: true });
    try {
      if (Object.prototype.hasOwnProperty.call(nav, 'webdriver')) delete nav.webdriver;
    } catch (_) {}

    // Keep navigator.platform and userAgentData.platform consistent with the UA.
    let navPlatform = String(nav.platform || '');
    let highPlatform = 'Linux';
    if (/Windows NT/i.test(ua)) {
      navPlatform = 'Win32';
      highPlatform = 'Windows';
    } else if (/Mac OS X|Macintosh/i.test(ua)) {
      navPlatform = 'MacIntel';
      highPlatform = 'macOS';
    } else if (/Android/i.test(ua)) {
      navPlatform = 'Linux armv8l';
      highPlatform = 'Android';
    } else if (/CrOS/i.test(ua)) {
      navPlatform = 'Linux x86_64';
      highPlatform = 'Chrome OS';
    } else if (/Linux/i.test(ua)) {
      navPlatform = /aarch64|arm64/i.test(ua) ? 'Linux aarch64' : 'Linux x86_64';
      highPlatform = 'Linux';
    }
    if (navPlatform && navPlatform !== nav.platform) {
      define(proto, 'platform', { get() { return navPlatform; }, enumerable: true });
    }

    // navigator.languages: never empty when a language is configured.
    try {
      const langs = nav.languages;
      if (!langs || !langs.length) {
        const list = Object.freeze(['en-US', 'en']);
        define(proto, 'languages', { get() { return list; }, enumerable: true });
        define(proto, 'language', { get() { return list[0]; }, enumerable: true });
      }
    } catch (_) {}

    // navigator.plugins / navigator.mimeTypes: Chrome always exposes the PDF
    // viewer entries; empty arrays are a strong automation tell.
    if (chromeLike && !worker && (!nav.plugins || nav.plugins.length === 0 || !nav.mimeTypes || nav.mimeTypes.length === 0)) {
      const makeArray = (Proto, tag, items) => {
        const arr = Object.create(Proto && Proto.prototype ? Proto.prototype : Object.prototype);
        items.forEach((entry, i) => {
          define(arr, String(i), { value: entry, enumerable: false });
        });
        define(arr, 'length', { value: items.length, enumerable: true });
        define(arr, 'item', {
          value: function item(i) { return items[i] || null; },
          writable: true, enumerable: true,
        });
        define(arr, 'namedItem', {
          value: function namedItem(name) {
            for (const entry of items) {
              if (entry && entry.name === name) return entry;
            }
            return null;
          },
          writable: true, enumerable: true,
        });
        if (tag === 'PluginArray') {
          define(arr, 'refresh', { value: function refresh() {}, writable: true, enumerable: true });
        }
        define(arr, Symbol.toStringTag, { value: tag });
        return arr;
      };
      const mime = {
        type: 'application/pdf',
        suffixes: 'pdf',
        description: 'Portable Document Format',
      };
      const names = [
        ['PDF Viewer', 'internal-pdf-viewer', 'Portable Document Format'],
        ['Chrome PDF Viewer', 'internal-pdf-viewer', 'Portable Document Format'],
        ['Chromium PDF Viewer', 'internal-pdf-viewer', 'Portable Document Format'],
        ['Microsoft Edge PDF Viewer', 'internal-pdf-viewer', 'Portable Document Format'],
        ['WebKit built-in PDF', 'internal-pdf-viewer', 'Portable Document Format'],
      ];
      const pluginItems = names.map(([name, filename, description]) => {
        const plugin = {
          name, filename, description, length: 1,
          0: mime,
          item(i) { return i === 0 ? mime : null; },
          namedItem(n) { return n === mime.type ? mime : null; },
        };
        return plugin;
      });
      const plugins = makeArray(globalThis.PluginArray, 'PluginArray', pluginItems);
      const mimeTypes = makeArray(globalThis.MimeTypeArray, 'MimeTypeArray', [mime]);
      define(proto, 'plugins', { get() { return plugins; }, enumerable: true });
      define(proto, 'mimeTypes', { get() { return mimeTypes; }, enumerable: true });
    }

    // Minimal Permissions API so permission probes resolve instead of throwing.
    if (!worker && (!nav.permissions || typeof nav.permissions.query !== 'function')) {
      const permissions = {
        query(descriptor) {
          const name = descriptor && descriptor.name;
          let state = 'prompt';
          if (name === 'notifications' && typeof Notification !== 'undefined') {
            if (Notification.permission === 'granted') state = 'granted';
            else if (Notification.permission === 'denied') state = 'denied';
          }
          const status = {
            state,
            onchange: null,
            addEventListener() {},
            removeEventListener() {},
            dispatchEvent() { return true; },
          };
          return Promise.resolve(status);
        },
      };
      define(proto, 'permissions', { get() { return permissions; }, enumerable: true });
    }

    // window.chrome: present for a Chrome-like UA, absent otherwise.
    if (chromeLike && !worker) {
      if (!globalThis.chrome || typeof globalThis.chrome !== 'object') {
        const now = Date.now();
        const chrome = {
          app: {
            isInstalled: false,
            InstallState: { DISABLED: 'disabled', INSTALLED: 'installed', NOT_INSTALLED: 'not_installed' },
            RunningState: { CANNOT_RUN: 'cannot_run', READY_TO_RUN: 'ready_to_run', RUNNING: 'running' },
            getDetails() { return null; },
            getIsInstalled() { return false; },
          },
          runtime: {
            OnInstalledReason: {
              CHROME_UPDATE: 'chrome_update',
              INSTALL: 'install',
              SHARED_MODULE_UPDATE: 'shared_module_update',
              UPDATE: 'update',
            },
            PlatformOs: { ANDROID: 'android', CROS: 'cros', LINUX: 'linux', MAC: 'mac', OPENBSD: 'openbsd', WIN: 'win' },
            PlatformArch: { ARM: 'arm', ARM64: 'arm64', MIPS: 'mips', MIPS64: 'mips64', X86_32: 'x86-32', X86_64: 'x86-64' },
            connect() {},
            sendMessage() {},
          },
          csi() { return { onloadT: now, startE: now, pageT: 0, tran: 15 }; },
          loadTimes() {
            return {
              requestTime: now / 1000, startLoadTime: now / 1000, commitLoadTime: now / 1000,
              finishDocumentLoadTime: now / 1000, finishLoadTime: now / 1000,
              firstPaintTime: now / 1000, firstPaintAfterLoadTime: 0, navigationType: 'Other',
              wasFetchedViaSpdy: true, wasNpnNegotiated: true, npnNegotiatedProtocol: 'h2',
              wasAlternateProtocolAvailable: false, connectionInfo: 'h2',
            };
          },
        };
        try {
          Object.defineProperty(globalThis, 'chrome', {
            value: chrome, writable: true, configurable: true, enumerable: true,
          });
        } catch (_) {
          globalThis.chrome = chrome;
        }
      }
    } else if (!chromeLike) {
      try {
        if (globalThis.chrome !== undefined) delete globalThis.chrome;
      } catch (_) {}
    }

    // userAgentData coherence: a Chrome UA with an empty brands list is a tell.
    if (chromeLike && !worker && nav.userAgentData) {
      try {
        const brands = nav.userAgentData.brands;
        if (!brands || brands.length === 0) {
          const match = ua.match(/(?:Chrome|Chromium)\/(\d+)(?:\.(\d+))?(?:\.(\d+))?(?:\.(\d+))?/);
          if (match) {
            const major = match[1];
            const full = [match[1], match[2] || '0', match[3] || '0', match[4] || '0'].join('.');
            const brandList = Object.freeze([
              Object.freeze({ brand: 'Not.A/Brand', version: '99' }),
              Object.freeze({ brand: 'Chromium', version: major }),
              Object.freeze({ brand: 'Google Chrome', version: major }),
            ]);
            const fullList = Object.freeze([
              Object.freeze({ brand: 'Not.A/Brand', version: '99.0.0.0' }),
              Object.freeze({ brand: 'Chromium', version: full }),
              Object.freeze({ brand: 'Google Chrome', version: full }),
            ]);
            const uad = {
              get brands() { return brandList; },
              get mobile() { return false; },
              get platform() { return highPlatform; },
              getHighEntropyValues(hints) {
                const out = { brands: brandList, mobile: false, platform: highPlatform };
                const list = Array.isArray(hints) ? hints : [];
                if (list.includes('architecture')) out.architecture = /arm|aarch64/i.test(navPlatform) ? 'arm' : 'x86';
                if (list.includes('bitness')) out.bitness = '64';
                if (list.includes('formFactors')) out.formFactors = ['Desktop'];
                if (list.includes('fullVersionList')) out.fullVersionList = fullList;
                if (list.includes('model')) out.model = '';
                if (list.includes('platformVersion')) out.platformVersion = '';
                if (list.includes('uaFullVersion')) out.uaFullVersion = full;
                if (list.includes('wow64')) out.wow64 = false;
                return Promise.resolve(out);
              },
              toJSON() { return { brands: brandList, mobile: false, platform: highPlatform }; },
            };
            define(proto, 'userAgentData', { get() { return uad; }, enumerable: true });
            if (typeof globalThis.NavigatorUAData !== 'function') {
              define(globalThis, 'NavigatorUAData', {
                value: function NavigatorUAData() {}, writable: true, configurable: true,
              });
            }
          }
        }
      } catch (_) {}
    }
  } catch (_) {}
})();`
