package browserfetcher

// Internal (white-box) tests: unlike renderer_test.go (package
// browserfetcher_test), these exercise unexported helpers directly and use
// Renderer.Launch to inject a fake Browser/BrowserContext/Page tree, so
// Render's own logic -- context/route/cookie setup, timeout wiring,
// cancellation, response parsing, error propagation -- is covered without a
// real Playwright install or a real browser process. A fake embeds the
// relevant playwright interface (nil) and overrides only the methods
// Render actually calls; any unimplemented method would panic if called,
// which is the point -- it documents exactly what Render touches.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mxschmitt/playwright-go"

	"searchengine/internal/ports"
)

// --- fakes -----------------------------------------------------------------

type fakeRequest struct {
	playwright.Request
	url string
}

func (f fakeRequest) URL() string { return f.url }

type fakeRoute struct {
	playwright.Route
	req         fakeRequest
	continueErr error
	abortErr    error
	continued   *bool
	aborted     *bool
	abortedCode *string
}

func (f fakeRoute) Request() playwright.Request { return f.req }

func (f fakeRoute) Continue(...playwright.RouteContinueOptions) error {
	if f.continued != nil {
		*f.continued = true
	}
	return f.continueErr
}

func (f fakeRoute) Abort(errorCode ...string) error {
	if f.aborted != nil {
		*f.aborted = true
	}
	if f.abortedCode != nil && len(errorCode) > 0 {
		*f.abortedCode = errorCode[0]
	}
	return f.abortErr
}

type fakePage struct {
	playwright.Page
	gotoErr        error
	gotoCalledWith string
	waitErr        error
	content        string
	contentErr     error
	closed         *bool
	// block, if non-nil, is closed by the test to let a blocked Goto
	// return -- used to exercise Render's ctx-cancellation race.
	block chan struct{}
}

func (f *fakePage) Goto(url string, _ ...playwright.PageGotoOptions) (playwright.Response, error) {
	f.gotoCalledWith = url
	if f.block != nil {
		<-f.block
	}
	return nil, f.gotoErr
}

func (f *fakePage) WaitForLoadState(...playwright.PageWaitForLoadStateOptions) error {
	return f.waitErr
}

func (f *fakePage) Content(...playwright.PageContentOptions) (string, error) {
	return f.content, f.contentErr
}

func (f *fakePage) Close(...playwright.PageCloseOptions) error {
	if f.closed != nil {
		*f.closed = true
	}
	return nil
}

type fakeBrowserContext struct {
	playwright.BrowserContext
	newPage       *fakePage
	newPageErr    error
	routeErr      error
	addCookiesErr error
	gotCookies    []playwright.OptionalCookie
	closed        *bool
}

func (f *fakeBrowserContext) NewPage() (playwright.Page, error) {
	if f.newPageErr != nil {
		return nil, f.newPageErr
	}
	return f.newPage, nil
}

func (f *fakeBrowserContext) Route(_ any, handler func(playwright.Route), _ ...int) error {
	if f.routeErr != nil {
		return f.routeErr
	}
	// Invoke the handler once with an always-allowed request so Render's
	// own route-install call is exercised without needing a real network
	// stack -- the handler's own branching is covered directly in
	// TestSsrfRouteHandler.
	handler(fakeRoute{req: fakeRequest{url: "https://example.invalid/"}})
	return nil
}

func (f *fakeBrowserContext) AddCookies(cookies []playwright.OptionalCookie) error {
	f.gotCookies = cookies
	return f.addCookiesErr
}

func (f *fakeBrowserContext) Close(...playwright.BrowserContextCloseOptions) error {
	if f.closed != nil {
		*f.closed = true
	}
	return nil
}

type fakeBrowser struct {
	playwright.Browser
	ctx    *fakeBrowserContext
	ctxErr error
	closed bool
}

func (f *fakeBrowser) NewContext(...playwright.BrowserNewContextOptions) (playwright.BrowserContext, error) {
	if f.ctxErr != nil {
		return nil, f.ctxErr
	}
	return f.ctx, nil
}

func (f *fakeBrowser) Close(...playwright.BrowserCloseOptions) error {
	f.closed = true
	return nil
}

// alwaysAllow is an AllowURL override for Render tests: the real default
// (netguard.URLAllowed) does a DNS lookup, which would make these tests
// slow/flaky in a sandboxed-network environment for a URL whose
// reachability is irrelevant to what's being tested here.
func alwaysAllow(string) bool { return true }

// fixedLaunch returns a Renderer.Launch that always returns browser (no
// Playwright driver instance -- Close must tolerate a nil r.pw).
func fixedLaunch(browser playwright.Browser, err error) func(string) (*playwright.Playwright, playwright.Browser, error) {
	return func(string) (*playwright.Playwright, playwright.Browser, error) {
		if err != nil {
			return nil, nil, err
		}
		return nil, browser, nil
	}
}

// --- buildContextOptions -----------------------------------------------------

func TestBuildContextOptions(t *testing.T) {
	t.Run("empty options produce no overrides", func(t *testing.T) {
		got := buildContextOptions(ports.FetchOptions{})
		if got.UserAgent != nil {
			t.Errorf("expected no UserAgent override, got %v", *got.UserAgent)
		}
		if got.HttpCredentials != nil {
			t.Errorf("expected no HttpCredentials override, got %+v", got.HttpCredentials)
		}
	})

	t.Run("user agent set", func(t *testing.T) {
		got := buildContextOptions(ports.FetchOptions{UserAgent: "ua/1.0"})
		if got.UserAgent == nil || *got.UserAgent != "ua/1.0" {
			t.Errorf("expected UserAgent ua/1.0, got %v", got.UserAgent)
		}
	})

	t.Run("basic auth user only", func(t *testing.T) {
		got := buildContextOptions(ports.FetchOptions{BasicAuthUser: "admin"})
		if got.HttpCredentials == nil || got.HttpCredentials.Username != "admin" {
			t.Errorf("expected HttpCredentials.Username admin, got %+v", got.HttpCredentials)
		}
	})

	t.Run("basic auth pass only", func(t *testing.T) {
		got := buildContextOptions(ports.FetchOptions{BasicAuthPass: "secret"})
		if got.HttpCredentials == nil || got.HttpCredentials.Password != "secret" {
			t.Errorf("expected HttpCredentials.Password secret, got %+v", got.HttpCredentials)
		}
	})
}

// --- ssrfRouteHandler --------------------------------------------------------

func TestSsrfRouteHandler(t *testing.T) {
	t.Run("data URL always continues", func(t *testing.T) {
		continued := false
		route := fakeRoute{req: fakeRequest{url: "data:text/html,hi"}, continued: &continued}
		ssrfRouteHandler(func(string) bool { return false })(route)
		if !continued {
			t.Error("expected a data: URL to be continued regardless of allowURL")
		}
	})

	t.Run("allowed URL continues", func(t *testing.T) {
		continued := false
		route := fakeRoute{req: fakeRequest{url: "https://example.com/"}, continued: &continued}
		ssrfRouteHandler(func(string) bool { return true })(route)
		if !continued {
			t.Error("expected an allowed URL to be continued")
		}
	})

	t.Run("blocked URL aborts with blockedbyclient", func(t *testing.T) {
		aborted := false
		var code string
		route := fakeRoute{req: fakeRequest{url: "http://127.0.0.1/"}, aborted: &aborted, abortedCode: &code}
		ssrfRouteHandler(func(string) bool { return false })(route)
		if !aborted {
			t.Error("expected a blocked URL to be aborted")
		}
		if code != "blockedbyclient" {
			t.Errorf("expected abort code blockedbyclient, got %q", code)
		}
	})
}

// --- setCookies ---------------------------------------------------------------

func TestSetCookies(t *testing.T) {
	t.Run("empty cookie header is a no-op", func(t *testing.T) {
		bctx := &fakeBrowserContext{}
		if err := setCookies(bctx, "https://example.com/", ""); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if bctx.gotCookies != nil {
			t.Errorf("expected AddCookies not to be called, got %+v", bctx.gotCookies)
		}
	})

	t.Run("parses and forwards cookies scoped to url", func(t *testing.T) {
		bctx := &fakeBrowserContext{}
		if err := setCookies(bctx, "https://example.com/", "a=1; b=2"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(bctx.gotCookies) != 2 {
			t.Fatalf("expected 2 cookies, got %d: %+v", len(bctx.gotCookies), bctx.gotCookies)
		}
		for _, c := range bctx.gotCookies {
			if c.URL == nil || *c.URL != "https://example.com/" {
				t.Errorf("expected cookie %q scoped to the render URL, got %+v", c.Name, c.URL)
			}
		}
	})

	t.Run("propagates AddCookies error", func(t *testing.T) {
		wantErr := errors.New("add cookies failed")
		bctx := &fakeBrowserContext{addCookiesErr: wantErr}
		err := setCookies(bctx, "https://example.com/", "a=1")
		if !errors.Is(err, wantErr) {
			t.Fatalf("expected AddCookies error to propagate, got %v", err)
		}
	})
}

// --- New -----------------------------------------------------------------

func TestNew(t *testing.T) {
	r := New("firefox")
	if r.Engine != "firefox" {
		t.Errorf("expected Engine firefox, got %q", r.Engine)
	}
	if r.Launch != nil || r.AllowURL != nil {
		t.Error("expected New to leave Launch/AllowURL nil (defaults apply lazily)")
	}
}

// --- ensureBrowser / Launch ---------------------------------------------------

func TestEnsureBrowser(t *testing.T) {
	t.Run("falls back to the package default launcher when Launch is nil", func(t *testing.T) {
		browser := &fakeBrowser{}
		orig := defaultBrowserLauncher
		calledWithEngine := ""
		defaultBrowserLauncher = func(engine string) (*playwright.Playwright, playwright.Browser, error) {
			calledWithEngine = engine
			return nil, browser, nil
		}
		defer func() { defaultBrowserLauncher = orig }()

		r := &Renderer{Engine: "firefox"}
		got, err := r.ensureBrowser()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != playwright.Browser(browser) {
			t.Error("expected the package default launcher's browser to be used")
		}
		if calledWithEngine != "firefox" {
			t.Errorf("expected the default launcher to be called with engine firefox, got %q", calledWithEngine)
		}
	})

	t.Run("memoizes the launched browser", func(t *testing.T) {
		calls := 0
		browser := &fakeBrowser{}
		r := &Renderer{Engine: "chromium", Launch: func(engine string) (*playwright.Playwright, playwright.Browser, error) {
			calls++
			if engine != "chromium" {
				t.Errorf("expected engine chromium, got %q", engine)
			}
			return nil, browser, nil
		}}
		got1, err := r.ensureBrowser()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		got2, err := r.ensureBrowser()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got1 != got2 {
			t.Error("expected the same browser instance across calls")
		}
		if calls != 1 {
			t.Errorf("expected Launch to be called once (memoized), got %d calls", calls)
		}
	})

	t.Run("propagates a launch error", func(t *testing.T) {
		wantErr := errors.New("launch failed")
		r := &Renderer{Engine: "chromium", Launch: fixedLaunch(nil, wantErr)}
		if _, err := r.ensureBrowser(); !errors.Is(err, wantErr) {
			t.Fatalf("expected launch error to propagate, got %v", err)
		}
	})
}

// --- Close ---------------------------------------------------------------------

func TestClose(t *testing.T) {
	t.Run("no browser ever launched is a no-op", func(t *testing.T) {
		r := &Renderer{Engine: "chromium"}
		if err := r.Close(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("closes a launched browser with no Playwright driver recorded", func(t *testing.T) {
		browser := &fakeBrowser{}
		r := &Renderer{Engine: "chromium", Launch: fixedLaunch(browser, nil)}
		if _, err := r.ensureBrowser(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if err := r.Close(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !browser.closed {
			t.Error("expected the browser to be closed")
		}
		// A second Close is a no-op (r.browser was reset to nil).
		if err := r.Close(); err != nil {
			t.Fatalf("unexpected error on second Close: %v", err)
		}
	})
}

// --- Render --------------------------------------------------------------------

func newHappyRenderer() (*Renderer, *fakePage, *fakeBrowserContext) {
	page := &fakePage{content: "<html>ok</html>"}
	bctx := &fakeBrowserContext{newPage: page}
	browser := &fakeBrowser{ctx: bctx}
	r := &Renderer{Engine: "chromium", Launch: fixedLaunch(browser, nil), AllowURL: alwaysAllow}
	return r, page, bctx
}

func TestRender_HappyPath(t *testing.T) {
	r, page, _ := newHappyRenderer()
	html, err := r.Render(context.Background(), "https://example.com/", ports.FetchOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if html != "<html>ok</html>" {
		t.Errorf("expected the page's content, got %q", html)
	}
	if page.gotoCalledWith != "https://example.com/" {
		t.Errorf("expected Goto to be called with the render URL, got %q", page.gotoCalledWith)
	}
}

func TestRender_EnsureBrowserError(t *testing.T) {
	wantErr := errors.New("boom")
	r := &Renderer{Engine: "chromium", Launch: fixedLaunch(nil, wantErr)}
	if _, err := r.Render(context.Background(), "https://example.com/", ports.FetchOptions{}); !errors.Is(err, wantErr) {
		t.Fatalf("expected ensureBrowser's error to propagate, got %v", err)
	}
}

func TestRender_NewContextError(t *testing.T) {
	wantErr := errors.New("new context failed")
	browser := &fakeBrowser{ctxErr: wantErr}
	r := &Renderer{Engine: "chromium", Launch: fixedLaunch(browser, nil)}
	_, err := r.Render(context.Background(), "https://example.com/", ports.FetchOptions{})
	if err == nil || !strings.Contains(err.Error(), "creating browser context") {
		t.Fatalf("expected a browser-context creation error, got %v", err)
	}
}

func TestRender_RouteInstallError(t *testing.T) {
	wantErr := errors.New("route install failed")
	bctx := &fakeBrowserContext{newPage: &fakePage{}, routeErr: wantErr}
	browser := &fakeBrowser{ctx: bctx}
	r := &Renderer{Engine: "chromium", Launch: fixedLaunch(browser, nil)}
	_, err := r.Render(context.Background(), "https://example.com/", ports.FetchOptions{})
	if err == nil || !strings.Contains(err.Error(), "installing SSRF request guard") {
		t.Fatalf("expected an SSRF-guard install error, got %v", err)
	}
}

func TestRender_SetCookiesError(t *testing.T) {
	wantErr := errors.New("add cookies failed")
	bctx := &fakeBrowserContext{newPage: &fakePage{}, addCookiesErr: wantErr}
	browser := &fakeBrowser{ctx: bctx}
	r := &Renderer{Engine: "chromium", Launch: fixedLaunch(browser, nil), AllowURL: alwaysAllow}
	_, err := r.Render(context.Background(), "https://example.com/", ports.FetchOptions{Cookie: "a=1"})
	if err == nil || !strings.Contains(err.Error(), "setting cookies") {
		t.Fatalf("expected a cookie-setting error, got %v", err)
	}
}

func TestRender_NewPageError(t *testing.T) {
	wantErr := errors.New("new page failed")
	bctx := &fakeBrowserContext{newPageErr: wantErr}
	browser := &fakeBrowser{ctx: bctx}
	r := &Renderer{Engine: "chromium", Launch: fixedLaunch(browser, nil), AllowURL: alwaysAllow}
	_, err := r.Render(context.Background(), "https://example.com/", ports.FetchOptions{})
	if err == nil || !strings.Contains(err.Error(), "opening page") {
		t.Fatalf("expected a page-open error, got %v", err)
	}
}

func TestRender_GotoError(t *testing.T) {
	wantErr := errors.New("goto failed")
	page := &fakePage{gotoErr: wantErr}
	bctx := &fakeBrowserContext{newPage: page}
	browser := &fakeBrowser{ctx: bctx}
	r := &Renderer{Engine: "chromium", Launch: fixedLaunch(browser, nil), AllowURL: alwaysAllow}
	_, err := r.Render(context.Background(), "https://example.com/", ports.FetchOptions{})
	if err == nil || !strings.Contains(err.Error(), "rendering") {
		t.Fatalf("expected a rendering error, got %v", err)
	}
}

func TestRender_ContentError(t *testing.T) {
	wantErr := errors.New("content failed")
	page := &fakePage{contentErr: wantErr}
	bctx := &fakeBrowserContext{newPage: page}
	browser := &fakeBrowser{ctx: bctx}
	r := &Renderer{Engine: "chromium", Launch: fixedLaunch(browser, nil), AllowURL: alwaysAllow}
	_, err := r.Render(context.Background(), "https://example.com/", ports.FetchOptions{})
	if err == nil || !strings.Contains(err.Error(), "reading rendered content") {
		t.Fatalf("expected a content-read error, got %v", err)
	}
}

func TestRender_MaxResponseBytesTruncates(t *testing.T) {
	page := &fakePage{content: "0123456789abcdef"}
	bctx := &fakeBrowserContext{newPage: page}
	browser := &fakeBrowser{ctx: bctx}
	r := &Renderer{Engine: "chromium", Launch: fixedLaunch(browser, nil), AllowURL: alwaysAllow}
	html, err := r.Render(context.Background(), "https://example.com/", ports.FetchOptions{MaxResponseBytes: 5})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if html != "01234" {
		t.Errorf("expected truncated content, got %q", html)
	}
}

func TestRender_FetchTimeoutSecondsSetsGotoTimeout(t *testing.T) {
	// Indirectly verified via the happy path not erroring with a timeout
	// set -- gotoOpts.Timeout isn't observable through the Page interface,
	// so this just exercises the >0 branch for coverage of the wiring.
	r, _, _ := newHappyRenderer()
	if _, err := r.Render(context.Background(), "https://example.com/", ports.FetchOptions{FetchTimeoutSeconds: 30}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRender_ContextCancellation(t *testing.T) {
	block := make(chan struct{})
	page := &fakePage{block: block}
	closed := false
	page.closed = &closed
	bctx := &fakeBrowserContext{newPage: page}
	browser := &fakeBrowser{ctx: bctx}
	r := &Renderer{Engine: "chromium", Launch: fixedLaunch(browser, nil), AllowURL: alwaysAllow}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := r.Render(ctx, "https://example.com/", ports.FetchOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	close(block) // let the blocked goroutine's Goto return, avoiding a leak
	if !closed {
		t.Error("expected the in-flight page to be closed on cancellation")
	}
}
