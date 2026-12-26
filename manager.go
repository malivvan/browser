package browser

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	browser "github.com/malivvan/browser/bindings"
)

// Owner identifies the caller of a browser session: the companion's thread or
// a subagent run.
type Owner string

// CompanionOwner is the owner key for the companion's own turns.
func CompanionOwner() Owner { return Owner("companion") }

// AgentOwner is the owner key for a forked subagent run.
func AgentOwner(ref string) Owner { return Owner("agent:" + strings.TrimSpace(ref)) }

type ownerContextKey struct{}

// WithOwner attaches a browser owner to ctx. cmd/serve installs the companion
// thread id as the owner; the toolkit installs the subagent ref.
func WithOwner(ctx context.Context, owner Owner) context.Context {
	if strings.TrimSpace(string(owner)) == "" {
		owner = CompanionOwner()
	}
	return context.WithValue(ctx, ownerContextKey{}, owner)
}

// OwnerFromContext returns the owner carried by ctx, defaulting to the
// companion's owner.
func OwnerFromContext(ctx context.Context) Owner {
	if ctx != nil {
		if owner, ok := ctx.Value(ownerContextKey{}).(Owner); ok && strings.TrimSpace(string(owner)) != "" {
			return owner
		}
	}
	return CompanionOwner()
}

// CaptchaConfig configures the hidden CapSolver provider. Solving is enabled
// only when APIKey is non-empty.
type CaptchaConfig struct {
	APIKey           string
	DefaultTimeout   time.Duration
	PollInterval     time.Duration
	PerSessionBudget int
	PerPageBudget    int
}

// SeedPage is a read-only description of a page open in a parent owner's
// browser, handed to a child owner when it is created. It carries no live
// handles, cookies or engine state.
type SeedPage struct {
	URL     string `json:"url"`
	Title   string `json:"title"`
	Excerpt string `json:"excerpt,omitempty"`
}

// TabInfo describes one open tab of a page.
type TabInfo struct {
	URL     string `json:"url"`
	Title   string `json:"title"`
	Active  bool   `json:"active"`
	Seeded  bool   `json:"seeded,omitempty"`
	Excerpt string `json:"excerpt,omitempty"`
}

// CookieInfo is one cookie's metadata; the value is deliberately absent.
type CookieInfo struct {
	Name     string `json:"name"`
	Domain   string `json:"domain"`
	Path     string `json:"path"`
	Secure   bool   `json:"secure"`
	HTTPOnly bool   `json:"httpOnly"`
	SameSite string `json:"sameSite,omitempty"`
	HostOnly bool   `json:"hostOnly,omitempty"`
}

// StorageInfo is one storage entry's metadata; the value is deliberately absent.
type StorageInfo struct {
	Kind   string `json:"kind"`
	Origin string `json:"origin"`
	Key    string `json:"key"`
	Size   int    `json:"size"`
}

// Manager gives each concurrently-running owner its own embedded browser
// engine, cookie jar and profile, and hands subagents their parent's open
// pages as a read-only seed.
type Manager struct {
	cfg        TransportConfig
	hosts      []string
	capsolver  CaptchaConfig
	mu         sync.Mutex
	transports map[string]http.RoundTripper
	// pages holds one Page per (owner, profile key) so Chrome and Firefox (or
	// any two profiles) coexist without losing each other's engine, cookies
	// and tabs; active records each owner's current profile key.
	pages  map[string]*Page
	active map[Owner]string
	seeds  map[Owner][]SeedPage
}

// NewManager builds a browser manager from the resolved transport config, the
// network allowlist (empty permits any https host) and the CapSolver config.
func NewManager(cfg TransportConfig, hosts []string, capsolver CaptchaConfig) *Manager {
	cfg.AllowHosts = normalizeHosts(hosts)
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	return &Manager{
		cfg:        cfg,
		hosts:      cfg.AllowHosts,
		capsolver:  capsolver,
		transports: map[string]http.RoundTripper{},
		pages:      map[string]*Page{},
		active:     map[Owner]string{},
		seeds:      map[Owner][]SeedPage{},
	}
}

// CaptchaConfig returns the manager's CapSolver configuration.
func (m *Manager) CaptchaConfig() CaptchaConfig {
	if m == nil {
		return CaptchaConfig{}
	}
	return m.capsolver
}

// Hosts returns the network allowlist (a copy).
func (m *Manager) Hosts() []string {
	if m == nil {
		return nil
	}
	return append([]string(nil), m.hosts...)
}

// Profile returns the configured default profile key (""/"latest" allowed).
func (m *Manager) Profile() string {
	if m == nil {
		return ""
	}
	return m.cfg.Profile
}

// transportFor returns the cached stdlib transport for a profile override.
func (m *Manager) transportFor(profile string) (http.RoundTripper, error) {
	key := strings.ToLower(strings.TrimSpace(profile))
	if key == "" {
		key = strings.ToLower(strings.TrimSpace(m.cfg.Profile))
	}
	if key == "" {
		key = "latest"
	}
	m.mu.Lock()
	if t, ok := m.transports[key]; ok {
		m.mu.Unlock()
		return t, nil
	}
	m.mu.Unlock()
	cfg := m.cfg
	cfg.Profile = profile
	if strings.TrimSpace(profile) == "" {
		cfg.Profile = m.cfg.Profile
	}
	t, err := NewTransport(cfg)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	if existing, ok := m.transports[key]; ok {
		m.mu.Unlock()
		if closer, ok := t.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
		return existing, nil
	}
	m.transports[key] = t
	m.mu.Unlock()
	return t, nil
}

func pageKey(owner Owner, profileKey string) string {
	return string(owner) + "\x00" + profileKey
}

// profileKey normalizes and validates a profile selector: empty keeps the
// configured default (or "latest"), and an unknown key is refused before any
// page or engine is created.
func (m *Manager) profileKey(profile string) (string, error) {
	target := strings.TrimSpace(profile)
	if target == "" {
		target = strings.TrimSpace(m.cfg.Profile)
	}
	if target == "" {
		target = "latest"
	}
	if _, err := ResolveProfile(target); err != nil {
		return "", err
	}
	return strings.ToLower(target), nil
}

// pageForKeyLocked returns the owner's page for one profile key, creating it
// lazily. The caller holds m.mu.
func (m *Manager) pageForKeyLocked(owner Owner, key string) *Page {
	pk := pageKey(owner, key)
	if p, ok := m.pages[pk]; ok {
		return p
	}
	p := &Page{
		m:           m,
		owner:       owner,
		profile:     key,
		refs:        map[string]browser.NodeHandle{},
		secretNodes: map[uint64]bool{},
		seeds:       append([]SeedPage(nil), m.seeds[owner]...),
	}
	m.pages[pk] = p
	return p
}

// Page returns the requesting owner's active-profile browser page, opening its
// engine on first use.
func (m *Manager) Page(ctx context.Context, owner Owner) (*Page, error) {
	if m == nil {
		return nil, errors.New("browser manager is unavailable")
	}
	if strings.TrimSpace(string(owner)) == "" {
		owner = CompanionOwner()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	active := m.active[owner]
	if active == "" {
		key, err := m.profileKey("")
		if err != nil {
			return nil, err
		}
		active = key
		m.active[owner] = key
	}
	return m.pageForKeyLocked(owner, active), nil
}

// PageForProfile makes profile the owner's active profile and returns that
// profile's page, creating its session on first use. Every other profile's page
// (engine, cookies, tabs) stays alive.
func (m *Manager) PageForProfile(ctx context.Context, owner Owner, profile string) (*Page, error) {
	if m == nil {
		return nil, errors.New("browser manager is unavailable")
	}
	if strings.TrimSpace(string(owner)) == "" {
		owner = CompanionOwner()
	}
	key, err := m.profileKey(profile)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.active[owner] = key
	p := m.pageForKeyLocked(owner, key)
	m.mu.Unlock()
	return p, nil
}

// SwitchProfile switches the owner's active browser profile to profile,
// preserving all other profiles' sessions. It is an alias of PageForProfile.
func (m *Manager) SwitchProfile(ctx context.Context, owner Owner, profile string) (*Page, error) {
	return m.PageForProfile(ctx, owner, profile)
}

// Profiles returns the profile keys with a live page for one owner, sorted.
func (m *Manager) Profiles(owner Owner) []string {
	if m == nil {
		return nil
	}
	if strings.TrimSpace(string(owner)) == "" {
		owner = CompanionOwner()
	}
	prefix := string(owner) + "\x00"
	m.mu.Lock()
	out := make([]string, 0, 2)
	for key := range m.pages {
		if strings.HasPrefix(key, prefix) {
			out = append(out, strings.TrimPrefix(key, prefix))
		}
	}
	m.mu.Unlock()
	sort.Strings(out)
	return out
}

// Session returns the engine session backing an owner's page (opening the
// page lazily). It is the engine-level seam tests use to verify each owner has
// its own engine.
func (m *Manager) Session(ctx context.Context, owner Owner) (*Session, error) {
	p, err := m.Page(ctx, owner)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ensureEngineLocked(ctx); err != nil {
		return nil, err
	}
	return p.engine, nil
}

// Inherit captures parent's currently open pages as a bounded, read-only seed
// for child. The child opens its own engine and may re-open any seeded URL;
// it never mutates the parent's tabs or cookies.
func (m *Manager) Inherit(ctx context.Context, parent, child Owner) error {
	if m == nil {
		return nil
	}
	parentPage, err := m.Page(ctx, parent)
	if err != nil {
		return err
	}
	seeds, err := parentPage.OpenPages(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.seeds[child] = seeds
	prefix := string(child) + "\x00"
	var childPages []*Page
	for key, page := range m.pages {
		if strings.HasPrefix(key, prefix) {
			childPages = append(childPages, page)
		}
	}
	m.mu.Unlock()
	for _, childPage := range childPages {
		childPage.mu.Lock()
		childPage.seeds = append([]SeedPage(nil), seeds...)
		childPage.mu.Unlock()
	}
	return nil
}

// Seeds returns the inherited page seeds for an owner.
func (m *Manager) Seeds(owner Owner) []SeedPage {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]SeedPage(nil), m.seeds[owner]...)
}

// Close releases every owner's engine and the shared transports.
func (m *Manager) Close(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	pages := make([]*Page, 0, len(m.pages))
	for _, p := range m.pages {
		pages = append(pages, p)
	}
	transports := make([]http.RoundTripper, 0, len(m.transports))
	for _, t := range m.transports {
		transports = append(transports, t)
	}
	m.pages = map[string]*Page{}
	m.active = map[Owner]string{}
	m.transports = map[string]http.RoundTripper{}
	m.mu.Unlock()
	var errs []error
	for _, p := range pages {
		if err := p.Close(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	for _, t := range transports {
		if closer, ok := t.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
	}
	return errors.Join(errs...)
}

// identityFor returns the HTTP identity (User-Agent and Client Hints) the
// transport applies to requests from a page with this profile key. The page
// context is created with the same User-Agent so navigator.userAgent and the
// HTTP header cannot disagree.
func (m *Manager) identityFor(profile string) headerIdentity {
	cfg := m.cfg
	if strings.TrimSpace(profile) != "" {
		cfg.Profile = profile
	}
	key, err := ProfileKey(cfg.Profile)
	if err != nil {
		key = ""
	}
	return resolveHeaderIdentity(cfg.UserAgent, key)
}

// Page is one owner's browser: its embedded engine, cookie jar, tabs, refs
// and snapshot state. Every method serializes on the page mutex.
type Page struct {
	m           *Manager
	owner       Owner
	mu          sync.Mutex
	engine      *Session
	context     browser.Context
	hasContext  bool
	tabs        []browser.Tab
	active      int
	profile     string
	refs        map[string]browser.NodeHandle
	logged      []string
	used        time.Time
	snap        *snapshotState
	seeds       []SeedPage
	discovered  []DeclaredTool
	webmcpAt    time.Time
	secretNodes map[uint64]bool
	// navCount counts navigations on the current tab; at the threshold the tab
	// is recycled so the engine can release the previous document's DOM/CSSOM.
	navCount int
	// engineClosed is the crash probe used by failed(); tests may replace it.
	engineClosed func(context.Context, browser.Tab) (bool, error)
}

const (
	viewportWidth  = 1280
	viewportHeight = 720
	maxSnapNodes   = 1000
	scriptMillis   = 5000
	// maxLoggedErrors bounds the page error list carried between snapshots.
	maxLoggedErrors = 64
	// maxNavigationsPerTab recycles a tab after this many navigations so the
	// previous documents' DOM/CSSOM heaps and resource caches can be freed.
	maxNavigationsPerTab = 16
)

// Owner returns the page's owner.
func (p *Page) Owner() Owner { return p.owner }

// Profile returns the active profile key.
func (p *Page) Profile() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if strings.TrimSpace(p.profile) == "" {
		return "latest"
	}
	return p.profile
}

func (p *Page) ensureEngineLocked(ctx context.Context) error {
	if p.engine != nil {
		return nil
	}
	transport, err := p.m.transportFor(p.profile)
	if err != nil {
		return err
	}
	// The engine sends every permitted exchange to the transport; the
	// transport's guard enforces the network policy (allowlist, https,
	// blocked IP ranges) on every request.
	client := Client{Transport: transport, AnyHost: true}
	engine, err := client.Open(ctx)
	if err != nil {
		return err
	}
	p.engine = engine
	p.hasContext = false
	p.tabs = nil
	p.active = 0
	p.refs = map[string]browser.NodeHandle{}
	p.snap = nil
	return nil
}

func (p *Page) ensureContextLocked(ctx context.Context) error {
	if p.hasContext {
		return nil
	}
	if err := p.ensureEngineLocked(ctx); err != nil {
		return err
	}
	// Give the context the same User-Agent the transport sends so the JS
	// navigator identity and the HTTP identity agree (an empty identity leaves
	// the engine's default, matching an untouched transport).
	ua := p.m.identityFor(p.profile).userAgent
	var userAgent *string
	if ua != "" {
		userAgent = &ua
	}
	c, err := browser.Unwrap(p.engine.NewContext(ctx, userAgent, nil))
	if err != nil {
		return err
	}
	if _, err := c.AddInitScript(ctx, coherenceInitScript(ua)); err != nil {
		return err
	}
	p.context = c
	p.hasContext = true
	return nil
}

// resetDocumentCachesLocked drops every Go-side table tied to the previous
// document. Called before a navigation or mount replaces the document.
func (p *Page) resetDocumentCachesLocked() {
	p.refs = map[string]browser.NodeHandle{}
	p.snap = nil
	p.secretNodes = map[uint64]bool{}
	p.discovered = nil
}

// recycleTabLocked drops the active tab and opens a fresh one in the same
// context, then clears the context's HTTP cache. Cookies, localStorage and the
// context identity survive; the previous document's DOM/CSSOM heap is released
// with the dropped tab resource.
func (p *Page) recycleTabLocked(ctx context.Context) error {
	if len(p.tabs) > 0 && p.active >= 0 && p.active < len(p.tabs) {
		old := p.tabs[p.active]
		_ = old.Drop(context.WithoutCancel(ctx))
		p.tabs = append(p.tabs[:p.active], p.tabs[p.active+1:]...)
		if p.active >= len(p.tabs) {
			p.active = len(p.tabs) - 1
		}
		if p.active < 0 {
			p.active = 0
		}
	}
	p.resetDocumentCachesLocked()
	if p.hasContext {
		_ = p.context.ClearCache(context.WithoutCancel(ctx))
	}
	return p.newTabLocked(ctx, "about:blank", "")
}

func (p *Page) ensureTabLocked(ctx context.Context) error {
	if len(p.tabs) > 0 && p.active >= 0 && p.active < len(p.tabs) {
		return nil
	}
	return p.newTabLocked(ctx, "about:blank", "")
}

func (p *Page) newTabLocked(ctx context.Context, rawURL, html string) error {
	if err := p.ensureContextLocked(ctx); err != nil {
		return err
	}
	if strings.TrimSpace(rawURL) == "" {
		rawURL = "about:blank"
	}
	tab, err := browser.Unwrap(p.context.OpenTab(ctx, rawURL, html))
	if err != nil {
		_, _ = p.OpenTabCount()
		return err
	}
	if _, err := browser.Unwrap(tab.SetViewport(ctx, viewportWidth, viewportHeight)); err != nil {
		return err
	}
	p.tabs = append(p.tabs, tab)
	p.active = len(p.tabs) - 1
	p.navCount = 0
	p.refs = map[string]browser.NodeHandle{}
	p.snap = nil
	p.discovered = nil
	p.secretNodes = map[uint64]bool{}
	return nil
}

// OpenTabCount reports how many tabs the page has opened.
func (p *Page) OpenTabCount() (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.tabs), nil
}

func (p *Page) tabLocked() (browser.Tab, error) {
	if len(p.tabs) == 0 || p.active < 0 || p.active >= len(p.tabs) {
		return browser.Tab{}, errors.New("no page is open: call browser_navigate first")
	}
	return p.tabs[p.active], nil
}

func (p *Page) activeHandleLocked() uint64 {
	if len(p.tabs) == 0 || p.active < 0 || p.active >= len(p.tabs) {
		return 0
	}
	return uint64(p.active + 1)
}

// Reset closes and forgets the engine so the next navigation opens a fresh
// one. A crashed engine leaves every call refusing, so the page is reset.
func (p *Page) resetLocked(ctx context.Context) {
	if p.engine != nil {
		_ = p.engine.Close(context.WithoutCancel(ctx))
	}
	p.engine = nil
	p.hasContext = false
	p.tabs = nil
	p.active = 0
	p.navCount = 0
	p.refs = map[string]browser.NodeHandle{}
	p.logged = nil
	p.snap = nil
	p.discovered = nil
	p.secretNodes = map[uint64]bool{}
}

// failed records an operation error and, when the engine itself died (the
// page's IsClosed call fails), resets the page and returns the clear
// "navigate again" error. A normal tool error is returned unchanged.
func (p *Page) failed(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	tab, tabErr := p.tabLocked()
	if tabErr != nil || p.engine == nil {
		return err
	}
	dead := isEngineTrap(err)
	if !dead {
		if p.engineClosed != nil {
			if _, probeErr := p.engineClosed(ctx, tab); probeErr != nil {
				dead = true
			}
		} else if _, probeErr := tab.IsClosed(ctx); probeErr != nil {
			dead = true
		}
	}
	if !dead {
		return err
	}
	p.resetLocked(ctx)
	cause, _, _ := strings.Cut(err.Error(), "\n")
	return fmt.Errorf("the page crashed the browser, which is closed: navigate to open a page again (%s)", cause)
}

// Close releases the page's engine and drops its references.
func (p *Page) Close(ctx context.Context) error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var err error
	if p.engine != nil {
		err = p.engine.Close(ctx)
	}
	p.engine = nil
	p.hasContext = false
	p.tabs = nil
	p.active = 0
	p.navCount = 0
	p.refs = map[string]browser.NodeHandle{}
	p.snap = nil
	p.secretNodes = map[uint64]bool{}
	return err
}

// SetProfile switches the owner's active browser profile through the manager
// and returns that profile's page. The previous profile's engine, cookies and
// tabs stay alive, so switching Chrome → Firefox → Chrome keeps each session.
// An empty profile keeps the configured default; an unknown key is refused.
func (p *Page) SetProfile(ctx context.Context, profile string) (*Page, error) {
	if p == nil || p.m == nil {
		return nil, errors.New("browser page is unavailable")
	}
	return p.m.SwitchProfile(ctx, p.owner, profile)
}

// LiveProfiles lists the profile keys with a live page for this owner.
func (p *Page) LiveProfiles() []string {
	if p == nil || p.m == nil {
		return nil
	}
	return p.m.Profiles(p.owner)
}

// CurrentURL returns the active tab's URL (or "" when no page is open).
func (p *Page) CurrentURL(ctx context.Context) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	tab, err := p.tabLocked()
	if err != nil {
		return ""
	}
	address, err := browser.Unwrap(tab.URL(ctx))
	if err != nil {
		return ""
	}
	return address
}

// NetworkLog returns the bounded recent HTTP exchanges of this page's engine
// session (oldest first). It is the Go-side observability seam for failed
// background requests (status 0 network errors, retries, refused hosts).
func (p *Page) NetworkLog() []NetworkLogEntry {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.engine == nil {
		return nil
	}
	return p.engine.NetworkLog()
}

// OpenPages lists the open pages as bounded read-only seeds.
func (p *Page) OpenPages(ctx context.Context) ([]SeedPage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]SeedPage, 0, len(p.tabs)+len(p.seeds))
	for i, tab := range p.tabs {
		address, err := browser.Unwrap(tab.URL(ctx))
		if err != nil || address == "" || address == "about:blank" {
			continue
		}
		title, _ := browser.Unwrap(tab.Title(ctx))
		excerpt := ""
		if i == p.active {
			if text, err := browser.Unwrap(tab.Text(ctx)); err == nil {
				excerpt = boundText(text, 300)
			}
		}
		out = append(out, SeedPage{URL: address, Title: title, Excerpt: excerpt})
		if len(out) >= 32 {
			break
		}
	}
	for _, seed := range p.seeds {
		out = append(out, seed)
		if len(out) >= 32 {
			break
		}
	}
	return out, nil
}

// Tabs lists the open tabs and the inherited seeds.
func (p *Page) Tabs(ctx context.Context) ([]TabInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]TabInfo, 0, len(p.tabs)+len(p.seeds))
	for i, tab := range p.tabs {
		address, _ := browser.Unwrap(tab.URL(ctx))
		title, _ := browser.Unwrap(tab.Title(ctx))
		out = append(out, TabInfo{URL: address, Title: title, Active: i == p.active})
	}
	for _, seed := range p.seeds {
		out = append(out, TabInfo{URL: seed.URL, Title: seed.Title, Seeded: true, Excerpt: seed.Excerpt})
	}
	return out, nil
}

// NewTab opens a new tab in the owner's browser and makes it active. The html
// argument is for offline fixtures; production navigation passes "".
func (p *Page) NewTab(ctx context.Context, rawURL, html string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if rawURL != "" && rawURL != "about:blank" {
		u, err := url.Parse(rawURL)
		if err != nil {
			return err
		}
		if err := CheckURLPolicy(u, p.m.hosts); err != nil {
			return err
		}
	}
	return p.newTabLocked(ctx, rawURL, html)
}

// CloseTab closes the active tab and selects the previous one.
func (p *Page) CloseTab(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.tabs) == 0 {
		return errors.New("no tab is open")
	}
	tab := p.tabs[p.active]
	_ = tab.Drop(ctx)
	p.tabs = append(p.tabs[:p.active], p.tabs[p.active+1:]...)
	if p.active >= len(p.tabs) {
		p.active = len(p.tabs) - 1
	}
	if p.active < 0 {
		p.active = 0
	}
	p.refs = map[string]browser.NodeHandle{}
	p.snap = nil
	p.discovered = nil
	p.secretNodes = map[uint64]bool{}
	return nil
}

// SelectTab makes the tab at index active (0-based).
func (p *Page) SelectTab(index int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if index < 0 || index >= len(p.tabs) {
		return fmt.Errorf("tab index %d is out of range (0..%d)", index, len(p.tabs)-1)
	}
	if p.active != index {
		p.active = index
		p.refs = map[string]browser.NodeHandle{}
		p.snap = nil
		p.secretNodes = map[uint64]bool{}
	}
	return nil
}

// Cookies returns the active context's cookies without their values.
func (p *Page) Cookies(ctx context.Context) ([]CookieInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ensureContextLocked(ctx); err != nil {
		return nil, err
	}
	cookies, err := p.context.Cookies(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]CookieInfo, 0, len(cookies))
	for _, c := range cookies {
		out = append(out, CookieInfo{
			Name: c.Name, Domain: c.Domain, Path: c.Path,
			Secure: c.Secure, HTTPOnly: c.HTTPOnly, SameSite: c.SameSite, HostOnly: c.HostOnly,
		})
	}
	return out, nil
}

// Storage returns localStorage and sessionStorage entry metadata without values.
func (p *Page) Storage(ctx context.Context) ([]StorageInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ensureContextLocked(ctx); err != nil {
		return nil, err
	}
	var out []StorageInfo
	tab, tabErr := p.tabLocked()
	origin := ""
	if tabErr == nil {
		if raw, err := browser.Unwrap(tab.URL(ctx)); err == nil {
			if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
				origin = u.Scheme + "://" + u.Host
			}
		}
	}
	if origin == "" {
		return out, nil
	}
	local, err := p.context.LocalStorage(ctx, origin)
	if err != nil {
		return nil, err
	}
	for _, entry := range local {
		out = append(out, StorageInfo{Kind: "localStorage", Origin: origin, Key: entry.Key, Size: len(entry.Value)})
	}
	if tabErr == nil {
		session, err := tab.SessionStorage(ctx, origin)
		if err != nil {
			return nil, err
		}
		for _, entry := range session {
			out = append(out, StorageInfo{Kind: "sessionStorage", Origin: origin, Key: entry.Key, Size: len(entry.Value)})
		}
	}
	return out, nil
}

// RemoveCookie deletes one cookie by name (exact, then case-insensitive) from
// the active context's jar by re-setting it with an expired Max-Age. It returns
// true when a matching cookie was removed. This is how a page is forced into a
// fresh, logged-out state.
func (p *Page) RemoveCookie(ctx context.Context, name string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ensureContextLocked(ctx); err != nil {
		return false, err
	}
	cookies, err := p.context.Cookies(ctx)
	if err != nil {
		return false, err
	}
	target := findCookie(cookies, name)
	if target == nil {
		return false, nil
	}
	host := target.Domain
	if target.HostOnly || host == "" {
		if tab, terr := p.tabLocked(); terr == nil {
			if raw, uerr := browser.Unwrap(tab.URL(ctx)); uerr == nil {
				if u, perr := url.Parse(raw); perr == nil {
					host = u.Hostname()
				}
			}
		}
	}
	if host == "" {
		return false, errors.New("browser: cannot scope cookie deletion without a host")
	}
	scheme := "https"
	if !target.Secure {
		scheme = "http"
	}
	header := target.Name + "=; Max-Age=0"
	if target.Path != "" {
		header += "; Path=" + target.Path
	}
	if !target.HostOnly && target.Domain != "" {
		header += "; Domain=" + target.Domain
	}
	if target.Secure {
		header += "; Secure"
	}
	if _, err := browser.Unwrap(p.context.SetCookie(ctx, (&url.URL{Scheme: scheme, Host: host, Path: "/"}).String(), header)); err != nil {
		return false, err
	}
	return true, nil
}

// ClearCookies removes every cookie from the active context's jar.
func (p *Page) ClearCookies(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ensureContextLocked(ctx); err != nil {
		return err
	}
	return p.context.ClearCookies(ctx)
}

// ClearStorage clears localStorage and sessionStorage for one origin (the
// current page's origin when empty).
func (p *Page) ClearStorage(ctx context.Context, origin string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ensureContextLocked(ctx); err != nil {
		return err
	}
	origin = strings.TrimSpace(origin)
	if origin == "" {
		tab, err := p.tabLocked()
		if err != nil {
			return err
		}
		if raw, err := browser.Unwrap(tab.URL(ctx)); err == nil {
			if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
				origin = u.Scheme + "://" + u.Host
			}
		}
	}
	if origin == "" {
		return errors.New("browser: no page is open and no origin was given: open a page first or name an origin")
	}
	if err := p.context.ClearLocalStorage(ctx, origin); err != nil {
		return err
	}
	tab, err := p.tabLocked()
	if err != nil {
		return err
	}
	return tab.ClearSessionStorage(ctx, origin)
}

func findCookie(cookies []browser.Cookie, name string) *browser.Cookie {
	for i := range cookies {
		if cookies[i].Name == name {
			return &cookies[i]
		}
	}
	for i := range cookies {
		if strings.EqualFold(cookies[i].Name, name) {
			return &cookies[i]
		}
	}
	return nil
}

// boundText trims text to at most limit runes.
func boundText(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
