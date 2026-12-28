package service

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	pathpkg "path"
	"regexp"
	"strings"

	"github.com/WatchBeam/clock"
	assetfs "github.com/elazarl/go-bindata-assetfs"
	shared_mdm "github.com/fleetdm/fleet/v4/pkg/mdm"
	"github.com/fleetdm/fleet/v4/server/bindata"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	"github.com/klauspost/compress/gzhttp"
)

func newBinaryFileSystem(root string) *assetfs.AssetFS {
	return &assetfs.AssetFS{
		Asset:     bindata.Asset,
		AssetDir:  bindata.AssetDir,
		AssetInfo: bindata.AssetInfo,
		Prefix:    root,
	}
}

func ServeFrontend(urlPrefix string, sandbox bool, logger *slog.Logger, serveCSP bool) http.Handler {
	herr := func(ctx context.Context, w http.ResponseWriter, err string) {
		logger.ErrorContext(ctx, err)
		http.Error(w, err, http.StatusInternalServerError)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		nonce, err := endpointer.WriteBrowserSecurityHeaders(w, serveCSP, serveCSP)
		if err != nil {
			herr(ctx, w, "write browser security headers err: "+err.Error())
			return
		}

		// The following check is to prevent a misconfigured osquery from submitting
		// data to the root endpoint (the osquery remote API uses POST for all its endpoints).
		// See https://github.com/fleetdm/fleet/issues/16182.
		if r.Method == "POST" {
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}

		fs := newBinaryFileSystem("/frontend")
		file, err := fs.Open("templates/react.tmpl")
		if err != nil {
			herr(ctx, w, "load react template: "+err.Error())
			return
		}
		data, err := io.ReadAll(file)
		if err != nil {
			herr(ctx, w, "read bindata file: "+err.Error())
			return
		}
		t, err := template.New("react").Parse(string(data))
		if err != nil {
			herr(ctx, w, "create react template: "+err.Error())
			return
		}
		serverType := "on-premise"
		if sandbox {
			serverType = "sandbox"
		}
		if err := t.Execute(w, struct {
			URLPrefix  string
			ServerType string
			CSPNonce   string
		}{
			URLPrefix:  urlPrefix,
			ServerType: serverType,
			CSPNonce:   nonce,
		}); err != nil {
			herr(ctx, w, "execute react template: "+err.Error())
			return
		}
	})
}

// ServeEndUserEnrollOTA implements the entrypoint handler for the /enroll
// path, used to add hosts in "BYOD" mode (currently, iPhone/iPad/Android).
func ServeEndUserEnrollOTA(
	svc fleet.Service,
	urlPrefix string,
	ds fleet.Datastore,
	kv fleet.KeyValueStore,
	clk clock.Clock,
	logger *slog.Logger,
	serveCSP bool,
) http.Handler {
	herr := func(ctx context.Context, w http.ResponseWriter, err string) {
		logger.ErrorContext(ctx, err)
		http.Error(w, err, http.StatusInternalServerError)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonce, err := endpointer.WriteBrowserSecurityHeaders(w, serveCSP, serveCSP)
		if err != nil {
			herr(r.Context(), w, "write browser security headers err: "+err.Error())
			return
		}
		ctx := r.Context()
		setupRequired, err := svc.SetupRequired(ctx)
		if err != nil {
			herr(ctx, w, "setup required err: "+err.Error())
			return
		}
		if setupRequired {
			herr(ctx, w, "fleet instance not setup")
			return
		}

		appCfg, err := ds.AppConfig(r.Context())
		if err != nil {
			herr(ctx, w, "load appconfig err: "+err.Error())
			return
		}
		appleManualEnrollmentBlocked := appCfg.MDM.OnlyAllowAppleBusinessEnrollment
		// The setting is Premium-only; a value left on after a downgrade to Free is ignored.
		androidManualEnrollmentBlocked := appCfg.MDM.OnlyAllowAndroidZeroTouchEnrollment && license.IsPremium(ctx)

		errorMsg := r.URL.Query().Get("error")
		if errorMsg != "" {
			if err := renderEnrollPage(w, appCfg, urlPrefix, "", errorMsg, nonce, appleManualEnrollmentBlocked, androidManualEnrollmentBlocked); err != nil {
				herr(ctx, w, err.Error())
			}
			return
		}

		enrollSecret := r.URL.Query().Get("enroll_secret")
		if enrollSecret == "" {
			if err := renderEnrollPage(w, appCfg, urlPrefix, "", "This URL is invalid. : Enroll secret is invalid. Please contact your IT admin.", nonce, appleManualEnrollmentBlocked, androidManualEnrollmentBlocked); err != nil {
				herr(ctx, w, err.Error())
			}
			return
		}

		authRequired, err := shared_mdm.RequiresEnrollOTAAuthentication(r.Context(), ds,
			enrollSecret, appCfg.MDM.MacOSSetup.EnableEndUserAuthentication)
		if err != nil {
			herr(ctx, w, "check if authentication is required err: "+err.Error())
			return
		}

		var cookieIdPRef string
		if authRequired {
			// check if authentication cookie is present, in which case we go ahead with
			// offering the enrollment profile to download.
			if byodCookie, _ := r.Cookie(shared_mdm.BYODIdpCookieName); byodCookie != nil && byodCookie.Value != "" {
				uuid, err := shared_mdm.ValidateBYODIdPSession(r.Context(), kv, clk, byodCookie.Value)
				var noSession *fleet.AuthRequiredError
				switch {
				case errors.As(err, &noSession):
				case err != nil:
					herr(ctx, w, "resolve IdP session err: "+err.Error())
					return
				default:
					cookieIdPRef = uuid
				}
			}

			if cookieIdPRef == "" {
				// IdP authentication has not been completed yet, initiate it by
				// redirecting to the configured IdP provider.
				if err := initiateOTAEnrollSSO(svc, w, r, enrollSecret); err != nil {
					herr(ctx, w, "initiate IdP SSO authentication err: "+err.Error())
					return
				}
				return
			}
		}

		// if we get here, IdP SSO authentication is either not required, or has
		// been successfully completed (we have a cookie with the IdP account
		// reference).

		if err := renderEnrollPage(w, appCfg, urlPrefix, enrollSecret, "", nonce, appleManualEnrollmentBlocked, androidManualEnrollmentBlocked); err != nil {
			herr(ctx, w, err.Error())
			return
		}
	})
}

// ServeEndUserEnrollNextSteps implements the entrypoint handler for the
// /enroll/next-steps path, shown after an Android end user selects Enroll on
// the /enroll page.
//
// The page is informational, so it deliberately skips the setup check, enroll
// secret lookup, app config load and IdP session handling that /enroll
// performs. Reusing that handler would send a user who has already
// authenticated back through their IdP just to read the instructions.
func ServeEndUserEnrollNextSteps(urlPrefix string, logger *slog.Logger, serveCSP bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonce, err := endpointer.WriteBrowserSecurityHeaders(w, serveCSP, serveCSP)
		if err != nil {
			err = fmt.Errorf("write browser security headers err: %w", err)
			logger.ErrorContext(r.Context(), err.Error())
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		if err := executeEnrollTemplate(w, enrollPageData{
			URLPrefix: urlPrefix,
			CSPNonce:  nonce,
			NextSteps: true,
		}); err != nil {
			logger.ErrorContext(r.Context(), err.Error())
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
}

func generateEnrollOTAURL(fleetURL string, enrollSecret string) (string, error) {
	path, err := url.JoinPath(fleetURL, "/api/v1/fleet/enrollment_profiles/ota")
	if err != nil {
		return "", fmt.Errorf("creating path for end user ota enrollment url: %w", err)
	}

	enrollURL, err := url.Parse(path)
	if err != nil {
		return "", fmt.Errorf("parsing end user ota enrollment url: %w", err)
	}

	q := enrollURL.Query()
	q.Set("enroll_secret", enrollSecret)
	enrollURL.RawQuery = q.Encode()
	return enrollURL.String(), nil
}

type enrollPageData struct {
	EnrollURL                      string
	URLPrefix                      string
	ErrorMessage                   string
	AndroidMDMEnabled              bool
	MacMDMEnabled                  bool
	AndroidFeatureEnabled          bool
	CSPNonce                       string
	AppleManualEnrollmentBlocked   bool
	AndroidManualEnrollmentBlocked bool
	NextSteps                      bool
}

func executeEnrollTemplate(w io.Writer, pageData enrollPageData) error {
	fs := newBinaryFileSystem("/frontend")
	file, err := fs.Open("templates/enroll-ota.html")
	if err != nil {
		return fmt.Errorf("load enroll ota template: %w", err)
	}

	data, err := io.ReadAll(file)
	if err != nil {
		return fmt.Errorf("read bindata file: %w", err)
	}

	t, err := template.New("enroll-ota").Parse(string(data))
	if err != nil {
		return fmt.Errorf("create react template: %w", err)
	}

	if err := t.Execute(w, pageData); err != nil {
		return fmt.Errorf("execute react template: %w", err)
	}
	return nil
}

func renderEnrollPage(w io.Writer, appCfg *fleet.AppConfig, urlPrefix, enrollSecret, errorMessage, nonce string, appleManualEnrollmentBlocked, androidManualEnrollmentBlocked bool) error {
	enrollURL, err := generateEnrollOTAURL(urlPrefix, enrollSecret)
	if err != nil {
		return fmt.Errorf("generate enroll ota url: %w", err)
	}
	return executeEnrollTemplate(w, enrollPageData{
		URLPrefix:                      urlPrefix,
		EnrollURL:                      enrollURL,
		ErrorMessage:                   errorMessage,
		AndroidMDMEnabled:              appCfg.MDM.AndroidEnabledAndConfigured,
		MacMDMEnabled:                  appCfg.MDM.EnabledAndConfigured,
		AndroidFeatureEnabled:          true,
		CSPNonce:                       nonce,
		AppleManualEnrollmentBlocked:   appleManualEnrollmentBlocked,
		AndroidManualEnrollmentBlocked: androidManualEnrollmentBlocked,
	})
}

func initiateOTAEnrollSSO(svc fleet.Service, w http.ResponseWriter, r *http.Request, enrollSecret string) error {
	requestURL := "/enroll?enroll_secret=" + url.QueryEscape(enrollSecret)
	// pass the fully_managed parameter for Android enrollments so that it is returned after the callback, else the
	// user won't get the android fully managed page
	if r.URL.Query().Get("fully_managed") == "true" {
		requestURL += "&fully_managed=true"
	}
	// Same with the byod modifier parameter for Apple enrollments
	if r.URL.Query().Get("byod") == "true" {
		requestURL += "&byod=true"
	}
	ssnID, ssnDurationSecs, idpURL, err := svc.InitiateMDMSSO(r.Context(), fleet.SSOInitiatorOTAEnroll, requestURL, "", "", nil)
	if err != nil {
		return err
	}
	setSSOCookie(w, ssnID, ssnDurationSecs)
	http.Redirect(w, r, idpURL, http.StatusSeeOther)
	return nil
}

// hashedAssetRe matches build-output filenames that embed a content hash, e.g.
// "bundle-3ccf015bc0fac64b4ce8.js" or "logo@1a2b3c4d.png". A content change
// produces a new hash and therefore a new URL, so these are safe to cache
// forever. Unhashed names (dev builds like "bundle.js") must keep revalidating.
var hashedAssetRe = regexp.MustCompile(`[-@][0-9a-f]{8,}\.[a-z0-9]+$`)

// ServeStaticAssets serves the embedded frontend assets under path. Requests for
// directories or missing files are passed to notFound (the frontend, which
// renders its 404 page) with a 404 status.
func ServeStaticAssets(path string, serveCSP bool, notFound http.Handler) http.Handler {
	return serveStaticAssets(path, serveCSP, newBinaryFileSystem("/assets"), notFound)
}

func serveStaticAssets(path string, serveCSP bool, assets http.FileSystem, notFound http.Handler) http.Handler {
	assets = noDirListingFS{assets}
	contentTypes := []string{"text/javascript", "text/css"}
	staticAssetsServer := endpointer.BrowserSecurityHeadersHandler(serveCSP, http.FileServer(assets))
	fileHandler := http.StripPrefix(path, assetCacheControl(staticAssetsServer))

	withOpts, err := gzhttp.NewWrapper(gzhttp.ContentTypes(contentTypes))
	if err == nil { // fall back to serving without gzip if serving with gzip somehow fails
		fileHandler = withOpts(fileHandler)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if name, ok := strings.CutPrefix(r.URL.Path, path); ok {
			f, err := assets.Open(pathpkg.Clean("/" + name))
			if errors.Is(err, fs.ErrNotExist) {
				w.Header().Set("Cache-Control", "no-cache")
				notFound.ServeHTTP(&notFoundStatusWriter{ResponseWriter: w}, r)
				return
			}
			if err == nil {
				_ = f.Close()
			}
		}
		fileHandler.ServeHTTP(w, r)
	})
}

// notFoundStatusWriter turns the frontend's 200 into a 404 while letting
// redirects (e.g. to setup or login) through unchanged.
type notFoundStatusWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (w *notFoundStatusWriter) WriteHeader(status int) {
	if !w.wroteHeader {
		w.wroteHeader = true
		if status == http.StatusOK {
			status = http.StatusNotFound
		}
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *notFoundStatusWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func (w *notFoundStatusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// noDirListingFS hides directories so http.FileServer returns 404 instead of
// an unauthenticated listing; individual files are still served.
type noDirListingFS struct {
	http.FileSystem
}

func (nfs noDirListingFS) Open(name string) (http.File, error) {
	f, err := nfs.FileSystem.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if info.IsDir() {
		_ = f.Close()
		return nil, fs.ErrNotExist
	}
	return f, nil
}

func assetCacheControl(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&cacheControlResponseWriter{ResponseWriter: w, path: r.URL.Path}, r)
	})
}

type cacheControlResponseWriter struct {
	http.ResponseWriter
	path        string
	wroteHeader bool
}

// WriteHeader decides Cache-Control from the final status so the long-lived
// immutable cache is applied only to successful responses for hashed assets.
// Caching a transient 404/500 would otherwise pin a broken asset at the browser/CDN.
func (w *cacheControlResponseWriter) WriteHeader(status int) {
	if !w.wroteHeader {
		w.wroteHeader = true
		if (status == http.StatusOK || status == http.StatusNotModified) && hashedAssetRe.MatchString(w.path) {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *cacheControlResponseWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func (w *cacheControlResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
