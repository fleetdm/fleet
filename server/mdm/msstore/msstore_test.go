package msstore

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	chatGPTIcon = "https://store-images.s-microsoft.com/image/apps.25486.14314868180609929.d43036af-4b49-4b9b-9813-b08bb6f34d9d.2677a83c-7089-494b-8392-4863e281b6b9"
	zdfIcon     = "https://store-images.s-microsoft.com/image/apps.15864.9007199266243258.62f340d3-9ee0-4f9f-84b3-2cf344fd9de9.b142f56f-5ba2-4150-91c7-fa37f0a98472"
	paintIcon   = "https://store-images.s-microsoft.com/image/apps.42280.13517568566615301.245faaad-842f-4b95-b18e-c5f951f3c0c5.3a9e5c75-ab6a-4366-8076-14137f776ab8"
	secret      = "SECRET-BODY"
)

type route struct {
	status int
	body   []byte
	gzip   bool
	slow   bool
}

// fakeStore serves routes keyed "manifest/<market>" or "products/<market>". Anything else is a real Store 404. It
// returns the requests it saw as "manifest/<ID>/<market>".
func fakeStore(t *testing.T, routes map[string]route) func() []string {
	notFound, err := os.ReadFile("testdata/not-found.json")
	require.NoError(t, err)

	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var kind, market string
		q := r.URL.Query()
		switch {
		case strings.HasPrefix(r.URL.Path, "/v9.0/packageManifests/"):
			kind, market = "manifest", q.Get("Market")
		case strings.HasPrefix(r.URL.Path, "/v9.0/products/"):
			kind, market = "products", q.Get("market")
			assert.Equal(t, "en-us", q.Get("locale"))
			assert.Equal(t, "Windows.Desktop", q.Get("deviceFamily"))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		mu.Lock()
		seen = append(seen, kind+"/"+r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]+"/"+market)
		mu.Unlock()

		rt, ok := routes[kind+"/"+market]
		if !ok {
			rt = route{status: http.StatusNotFound, body: notFound}
		}
		if rt.slow {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			return
		}
		if rt.gzip {
			w.Header().Set("Content-Encoding", "gzip")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rt.status)
		_, _ = w.Write(rt.body)
	}))
	t.Cleanup(srv.Close)
	dev_mode.SetOverride("FLEET_DEV_MICROSOFT_STORE_URL", srv.URL, t)

	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

// fixtures loads testdata/<id>-<kind>-<market>.json[.gz] as 200 routes.
func fixtures(t *testing.T, id string) map[string]route {
	files, err := filepath.Glob(filepath.Join("testdata", id+"-*"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	routes := map[string]route{}
	for _, f := range files {
		body, err := os.ReadFile(f)
		require.NoError(t, err)
		gz := strings.HasSuffix(f, ".gz")
		parts := strings.Split(strings.TrimSuffix(strings.TrimSuffix(filepath.Base(f), ".gz"), ".json"), "-")
		routes[parts[1]+"/"+parts[2]] = route{status: http.StatusOK, body: body, gzip: gz}
	}
	return routes
}

type installer struct{ typ, pfn string }

func manifestBody(t *testing.T, id string, versions ...[]installer) []byte {
	var vs []map[string]any
	for _, v := range versions {
		var ins []map[string]any
		for _, i := range v {
			ins = append(ins, map[string]any{"InstallerType": i.typ, "PackageFamilyName": i.pfn})
		}
		vs = append(vs, map[string]any{"DefaultLocale": map[string]any{"PackageName": "Synthetic"}, "Installers": ins})
	}
	b, err := json.Marshal(map[string]any{"Data": map[string]any{"PackageIdentifier": id, "Versions": vs}})
	require.NoError(t, err)
	return b
}

func ok(body []byte) route { return route{status: http.StatusOK, body: body} }

func allMarkets(kind, id string) []string {
	var out []string
	for _, m := range markets {
		out = append(out, kind+"/"+id+"/"+m)
	}
	return out
}

func TestGetApp(t *testing.T) {
	chatGPT := func(t *testing.T) map[string]route { return fixtures(t, "9PLM9XGG6VKS") }
	chatGPTManifestOnly := func(t *testing.T) map[string]route {
		return map[string]route{"manifest/US": chatGPT(t)["manifest/US"]}
	}

	cases := []struct {
		name     string
		input    string
		routes   func(t *testing.T) map[string]route
		want     *StoreApp
		wantErr  error
		classic  string
		requests []string
	}{
		{
			name:     "ChatGPT",
			input:    "9PLM9XGG6VKS",
			routes:   chatGPT,
			want:     &StoreApp{StoreID: "9PLM9XGG6VKS", Name: "ChatGPT", IconURL: chatGPTIcon, PackageFamilyName: "OpenAI.Codex_2p2nqsd0c76g0"},
			requests: []string{"manifest/9PLM9XGG6VKS/US", "products/9PLM9XGG6VKS/US"},
		},
		{
			name:     "lowercase input is stored uppercase",
			input:    "9plm9xgg6vks",
			routes:   chatGPT,
			want:     &StoreApp{StoreID: "9PLM9XGG6VKS", Name: "ChatGPT", IconURL: chatGPTIcon, PackageFamilyName: "OpenAI.Codex_2p2nqsd0c76g0"},
			requests: []string{"manifest/9PLM9XGG6VKS/US", "products/9PLM9XGG6VKS/US"},
		},
		{
			name:     "ZDF is found in GB after a US 404",
			input:    "9WZDNCRFJ2QK",
			routes:   func(t *testing.T) map[string]route { return fixtures(t, "9WZDNCRFJ2QK") },
			want:     &StoreApp{StoreID: "9WZDNCRFJ2QK", Name: "ZDF - Streaming und Live-TV", IconURL: zdfIcon, PackageFamilyName: "ZDFGemeinntzigeAnstaltdes.ZDFmediathek_h3zwtz978ayka"},
			requests: []string{"manifest/9WZDNCRFJ2QK/US", "manifest/9WZDNCRFJ2QK/GB", "products/9WZDNCRFJ2QK/GB"},
		},
		{
			name:   "Paint.NET has only a smaller logo",
			input:  "9NBHCS1LX4R0",
			routes: func(t *testing.T) map[string]route { return fixtures(t, "9NBHCS1LX4R0") },
			want:   &StoreApp{StoreID: "9NBHCS1LX4R0", Name: "Paint.NET", IconURL: paintIcon, PackageFamilyName: "dotPDNLLC.paint.net_h55e3w7q8jbva"},
		},
		{
			name:     "no listing in any market falls back to the package name",
			input:    "9PLM9XGG6VKS",
			routes:   chatGPTManifestOnly,
			want:     &StoreApp{StoreID: "9PLM9XGG6VKS", Name: "ChatGPT", PackageFamilyName: "OpenAI.Codex_2p2nqsd0c76g0"},
			requests: append([]string{"manifest/9PLM9XGG6VKS/US"}, allMarkets("products", "9PLM9XGG6VKS")...),
		},
		{
			name:  "msstore installer only in the second version",
			input: "9AAAAAAAAAAA",
			routes: func(t *testing.T) map[string]route {
				return map[string]route{"manifest/US": ok(manifestBody(t, "9AAAAAAAAAAA",
					[]installer{{"exe", ""}}, []installer{{"exe", ""}, {"msstore", "Vendor.App_2p2nqsd0c76g0"}}))}
			},
			want: &StoreApp{StoreID: "9AAAAAAAAAAA", Name: "Synthetic", PackageFamilyName: "Vendor.App_2p2nqsd0c76g0"},
		},
		{
			name:  "a manifest with no installers moves on to the next market",
			input: "9AAAAAAAAAAA",
			routes: func(t *testing.T) map[string]route {
				return map[string]route{
					"manifest/US": ok(manifestBody(t, "9AAAAAAAAAAA", []installer{})),
					"manifest/GB": ok(manifestBody(t, "9AAAAAAAAAAA", []installer{{"msstore", "Vendor.App_2p2nqsd0c76g0"}})),
				}
			},
			want: &StoreApp{StoreID: "9AAAAAAAAAAA", Name: "Synthetic", PackageFamilyName: "Vendor.App_2p2nqsd0c76g0"},
		},
		{
			name:  "a classic manifest stays classic when the listing lookup fails",
			input: "XP99J3KP4XZ4VV",
			routes: func(t *testing.T) map[string]route {
				r := fixtures(t, "XP99J3KP4XZ4VV")
				r["products/US"] = route{status: http.StatusServiceUnavailable, body: []byte(secret)}
				return r
			},
			classic: "Zoom Workplace",
		},
		{
			name:    "Zoom is classic",
			input:   "XP99J3KP4XZ4VV",
			routes:  func(t *testing.T) map[string]route { return fixtures(t, "XP99J3KP4XZ4VV") },
			classic: "Zoom Workplace",
		},
		{
			name:     "Teams is classic with a 2.2 MB manifest",
			input:    "XP8BT8DW290MPQ",
			routes:   func(t *testing.T) map[string]route { return fixtures(t, "XP8BT8DW290MPQ") },
			classic:  "Microsoft Teams",
			requests: []string{"manifest/XP8BT8DW290MPQ/US", "products/XP8BT8DW290MPQ/US"},
		},
		{
			name:     "Solitaire is a game with no package",
			input:    "9WZDNCRFHWD2",
			routes:   func(t *testing.T) map[string]route { return fixtures(t, "9WZDNCRFHWD2") },
			wantErr:  ErrNoPackage,
			requests: append(allMarkets("manifest", "9WZDNCRFHWD2"), "products/9WZDNCRFHWD2/US"),
		},
		{
			name:    "Minecraft has a listing and no package",
			input:   "9NBLGGH2JHXJ",
			routes:  func(t *testing.T) map[string]route { return fixtures(t, "9NBLGGH2JHXJ") },
			wantErr: ErrNoPackage,
		},
		{
			name:     "nonexistent ID has no listing",
			input:    "9ZZZZZZZZZZZ",
			routes:   func(t *testing.T) map[string]route { return nil },
			wantErr:  ErrNoListing,
			requests: append(allMarkets("manifest", "9ZZZZZZZZZZZ"), allMarkets("products", "9ZZZZZZZZZZZ")...),
		},
		{
			name:     "padded ID is rejected without a request",
			input:    " 9PLM9XGG6VKS",
			routes:   chatGPT,
			wantErr:  ErrNoListing,
			requests: []string{},
		},
		{
			name:     "full URL is rejected without a request",
			input:    "https://apps.microsoft.com/detail/9PLM9XGG6VKS",
			routes:   chatGPT,
			wantErr:  ErrNoListing,
			requests: []string{},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			requests := fakeStore(t, c.routes(t))
			app, err := GetApp(t.Context(), c.input)
			switch {
			case c.classic != "":
				var classic *ClassicAppError
				require.ErrorAs(t, err, &classic)
				assert.Equal(t, c.classic, classic.Name)
				assert.Nil(t, app)
			case c.wantErr != nil:
				require.ErrorIs(t, err, c.wantErr)
				assert.Nil(t, app)
			default:
				require.NoError(t, err)
				assert.Equal(t, c.want, app)
			}
			if c.requests != nil {
				got := requests()
				if got == nil {
					got = []string{}
				}
				assert.Equal(t, c.requests, got)
			}
		})
	}
}

func TestGetAppUnreachable(t *testing.T) {
	chatGPTManifest := func(t *testing.T) route { return fixtures(t, "9PLM9XGG6VKS")["manifest/US"] }
	secretBody := []byte(`{"Data":{"PackageIdentifier":"` + secret + `"}}`)
	products400, err := os.ReadFile("testdata/products-400.json")
	require.NoError(t, err)

	cases := []struct {
		name   string
		routes func(t *testing.T) map[string]route
		// requests is how many requests GetApp makes before it gives up.
		requests int
	}{
		{
			name: "manifest 5xx",
			routes: func(t *testing.T) map[string]route {
				return map[string]route{"manifest/US": {status: 503, body: secretBody}}
			},
			requests: 1,
		},
		{
			name: "manifest 400",
			routes: func(t *testing.T) map[string]route {
				return map[string]route{"manifest/US": {status: 400, body: secretBody}}
			},
			requests: 1,
		},
		{
			name: "5xx after a 404 stops the market loop",
			routes: func(t *testing.T) map[string]route {
				return map[string]route{"manifest/GB": {status: 500, body: secretBody}}
			},
			requests: 2,
		},
		{
			name: "malformed manifest JSON",
			routes: func(t *testing.T) map[string]route {
				return map[string]route{"manifest/US": ok([]byte(`{"Data":"` + secret))}
			},
			requests: 1,
		},
		{
			name: "manifest over 8 MiB",
			routes: func(t *testing.T) map[string]route {
				return map[string]route{"manifest/US": ok(append(append([]byte(`{"Data":null,"Pad":"`+secret), bytes.Repeat([]byte("a"), maxManifestBytes)...), `"}`...))}
			},
			requests: 1,
		},
		{
			name: "mismatched PackageIdentifier",
			routes: func(t *testing.T) map[string]route {
				return map[string]route{"manifest/US": ok(manifestBody(t, "9AAAAAAAAAAA", []installer{{"msstore", "Vendor.App_2p2nqsd0c76g0"}}))}
			},
			requests: 1,
		},
		{
			name: "msstore installer with no package family name",
			routes: func(t *testing.T) map[string]route {
				return map[string]route{"manifest/US": ok(manifestBody(t, "9PLM9XGG6VKS", []installer{{"msstore", ""}}))}
			},
			requests: 1,
		},
		{
			name: "products 400",
			routes: func(t *testing.T) map[string]route {
				return map[string]route{"manifest/US": chatGPTManifest(t), "products/US": {status: 400, body: products400}}
			},
			requests: 2,
		},
		{
			name: "products 5xx",
			routes: func(t *testing.T) map[string]route {
				return map[string]route{"manifest/US": chatGPTManifest(t), "products/US": {status: 502, body: secretBody}}
			},
			requests: 2,
		},
		{
			name: "products over 1 MiB",
			routes: func(t *testing.T) map[string]route {
				return map[string]route{"manifest/US": chatGPTManifest(t), "products/US": ok(append(append([]byte(`{"Payload":null,"Pad":"`+secret), bytes.Repeat([]byte("a"), maxProductsBytes)...), `"}`...))}
			},
			requests: 2,
		},
		{
			name: "products 5xx while deciding no package",
			routes: func(t *testing.T) map[string]route {
				return map[string]route{"products/US": {status: 500, body: secretBody}}
			},
			requests: len(markets) + 1,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			requests := fakeStore(t, c.routes(t))
			app, err := GetApp(t.Context(), "9PLM9XGG6VKS")
			require.ErrorIs(t, err, ErrUnreachable)
			assert.Nil(t, app)
			assert.NotContains(t, err.Error(), secret)
			assert.NotContains(t, err.Error(), "9AAAAAAAAAAA")
			assert.NotContains(t, err.Error(), "productId")
			assert.Len(t, requests(), c.requests)
		})
	}

	t.Run("bad package family names", func(t *testing.T) {
		for _, pfn := range []string{
			"Vendor‘App_2p2nqsd0c76g0",
			"Vendor’App_2p2nqsd0c76g0",
			"Vendor‚App_2p2nqsd0c76g0",
			"Vendor‛App_2p2nqsd0c76g0",
			"Vendor'App_2p2nqsd0c76g0",
			"Vendor*App_2p2nqsd0c76g0",
			"Vendor?App_2p2nqsd0c76g0",
			"Vendor[App_2p2nqsd0c76g0",
			"Vendor.App_2P2NQSD0C76G0",
			"Vendor.App",
		} {
			t.Run(pfn, func(t *testing.T) {
				fakeStore(t, map[string]route{"manifest/US": ok(manifestBody(t, "9PLM9XGG6VKS", []installer{{"msstore", pfn}}))})
				_, err := GetApp(t.Context(), "9PLM9XGG6VKS")
				require.ErrorIs(t, err, ErrUnreachable)
				assert.NotContains(t, err.Error(), pfn)
			})
		}
	})

	t.Run("slow server", func(t *testing.T) {
		orig := timeout
		timeout = 100 * time.Millisecond
		t.Cleanup(func() { timeout = orig })

		fakeStore(t, map[string]route{"manifest/US": {slow: true}})
		start := time.Now()
		_, err := GetApp(t.Context(), "9PLM9XGG6VKS")
		require.ErrorIs(t, err, ErrUnreachable)
		assert.Less(t, time.Since(start), 2*time.Second)
	})
}

func TestPickIcon(t *testing.T) {
	const host = "https://store-images.s-microsoft.com/image/"
	logo := func(w int, u string) storeImage { return storeImage{ImageType: "logo", Width: w, Height: w, URL: u} }

	cases := []struct {
		name   string
		images []storeImage
		want   string
	}{
		{"100x100 present", []storeImage{logo(50, host+"50"), logo(100, host+"100"), logo(300, host+"300")}, host + "100"},
		{"smallest larger", []storeImage{logo(300, host+"300"), logo(150, host+"150")}, host + "150"},
		{"=source gets a height", []storeImage{logo(300, host+"x?format=source")}, host + "x?format=source&h=100"},
		{"=source pushed over 255 keeps the original", []storeImage{logo(300, host+strings.Repeat("a", 255-len(host)-len("=source"))+"=source")}, host + strings.Repeat("a", 255-len(host)-len("=source")) + "=source"},
		{"largest smaller", []storeImage{logo(50, host+"50"), logo(75, host+"75")}, host + "75"},
		{"wrong host", []storeImage{logo(100, "https://images-eds-ssl.xboxlive.com/image?url=x&format=source")}, ""},
		{"lookalike host", []storeImage{logo(100, "https://store-images.s-microsoft.com.example.com/x")}, ""},
		{"userinfo", []storeImage{logo(100, "https://evil@store-images.s-microsoft.com/x")}, ""},
		{"over 255", []storeImage{logo(100, host+strings.Repeat("a", 256-len(host)))}, ""},
		{"exactly 255", []storeImage{logo(100, host+strings.Repeat("a", 255-len(host)))}, host + strings.Repeat("a", 255-len(host))},
		{"wrong host skipped for a valid one", []storeImage{logo(100, "https://example.com/x"), logo(300, host+"300")}, host + "300"},
		{"protocol-relative", []storeImage{logo(100, "//store-images.s-microsoft.com/image/x")}, host + "x"},
		{"http", []storeImage{logo(100, "http://store-images.s-microsoft.com/image/x")}, host + "x"},
		{"screenshots ignored", []storeImage{{ImageType: "screenshot", Width: 100, Height: 100, URL: host + "s"}}, ""},
		{"no images", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, pickIcon(c.images))
		})
	}
}

func TestCleanName(t *testing.T) {
	assert.Equal(t, "ChatGPT", cleanName(" Chat\x00G\nP\u0085T\x1b "))
	long := strings.Repeat("é", 300)
	assert.Equal(t, strings.Repeat("é", 255), cleanName(long))
}

func TestLooksLikeStoreID(t *testing.T) {
	for _, s := range []string{"9PLM9XGG6VKS", "9plm9xgg6vks", "XP99J3KP4XZ4VV"} {
		assert.True(t, LooksLikeStoreID(s), s)
	}
	for _, s := range []string{"", "389801252", "123456789012", "com.android.chrome", " 9PLM9XGG6VKS", "9PLM9XGG6VK", "XP99J3KP4XZ4VVA", "9PLM9XGG-VKS"} {
		assert.False(t, LooksLikeStoreID(s), s)
	}
}

func TestIsValidStoreID(t *testing.T) {
	for _, s := range []string{"9PLM9XGG6VKS", "9plm9xgg6vks", "XP99J3KP4XZ4VV"} {
		assert.True(t, IsValidStoreID(s), s)
	}
	for _, s := range []string{"", "not_a_valid_app_lowercase", " 9PLM9XGG6VKS", "9PLM9XGG6VK", "XP99J3KP4XZ4VVA", "9PLM9XGG-VKS", "com.android.chrome", "ıııııııııııı"} {
		assert.False(t, IsValidStoreID(s), s)
	}
}

func TestSubstituteStoreVariables(t *testing.T) {
	const id, pfn = "9PLM9XGG6VKS", "OpenAI.Codex_2p2nqsd0c76g0"

	t.Run("default scripts", func(t *testing.T) {
		install, err := SubstituteStoreVariables(DefaultInstallScript, id, pfn)
		require.NoError(t, err)
		assert.Contains(t, install, "$storeId           = '9PLM9XGG6VKS'\n")
		assert.Contains(t, install, "$packageFamilyName = 'OpenAI.Codex_2p2nqsd0c76g0'\n")

		uninstall, err := SubstituteStoreVariables(DefaultUninstallScript, id, pfn)
		require.NoError(t, err)
		assert.Contains(t, uninstall, "$packageFamilyName = 'OpenAI.Codex_2p2nqsd0c76g0'\n")

		for _, s := range []string{install, uninstall} {
			assert.NotContains(t, s, "MICROSOFT_STORE_ID")
			assert.NotContains(t, s, "PACKAGE_ID")
		}
	})

	t.Run("every variable form", func(t *testing.T) {
		in := "a $MICROSOFT_STORE_ID b\n" +
			"\"$MICROSOFT_STORE_ID\"\n" +
			"${MICROSOFT_STORE_ID}\n" +
			"\"${MICROSOFT_STORE_ID}\"\n" +
			"$PACKAGE_ID;\n" +
			"\"$PACKAGE_ID\"\n" +
			"${PACKAGE_ID}\n" +
			"\"${PACKAGE_ID}\"\n" +
			"$PACKAGE_IDX $MICROSOFT_STORE_IDX\n" +
			"$PACKAGE_ID"
		want := "a '9PLM9XGG6VKS' b\n" +
			"'9PLM9XGG6VKS'\n" +
			"'9PLM9XGG6VKS'\n" +
			"'9PLM9XGG6VKS'\n" +
			"'OpenAI.Codex_2p2nqsd0c76g0';\n" +
			"'OpenAI.Codex_2p2nqsd0c76g0'\n" +
			"'OpenAI.Codex_2p2nqsd0c76g0'\n" +
			"'OpenAI.Codex_2p2nqsd0c76g0'\n" +
			"$PACKAGE_IDX $MICROSOFT_STORE_IDX\n" +
			"'OpenAI.Codex_2p2nqsd0c76g0'"
		got, err := SubstituteStoreVariables(in, id, pfn)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	})

	t.Run("bad values", func(t *testing.T) {
		for _, badID := range []string{"", "9plm9xgg6vks", "9PLM9XGG6VK", "XP99J3KP4XZ4VVA", " 9PLM9XGG6VKS", "9PLM9XGG6VK'", "9PLM9XGG6V$X"} {
			got, err := SubstituteStoreVariables(DefaultInstallScript, badID, pfn)
			require.Error(t, err, badID)
			assert.Empty(t, got, badID)
		}
		for _, badPFN := range []string{
			"", "OpenAI.Codex", "OpenAI.Codex_2P2NQSD0C76G0", "Op_2p2nqsd0c76g0x",
			"Open‘AI_2p2nqsd0c76g0", "Open’AI_2p2nqsd0c76g0", "Open‚AI_2p2nqsd0c76g0", "Open‛AI_2p2nqsd0c76g0",
			"Open'AI_2p2nqsd0c76g0", "Open*AI_2p2nqsd0c76g0", "Open?AI_2p2nqsd0c76g0", "Open[AI_2p2nqsd0c76g0",
			"Open$AI_2p2nqsd0c76g0", "Open AI_2p2nqsd0c76g0",
		} {
			got, err := SubstituteStoreVariables(DefaultUninstallScript, id, badPFN)
			require.Error(t, err, badPFN)
			assert.Empty(t, got, badPFN)
		}
	})
}

func TestDefaultUninstallScriptClosesAppBeforeRemoval(t *testing.T) {
	closeIdx := strings.Index(DefaultUninstallScript, "Stop-Process")
	removeIdx := strings.Index(DefaultUninstallScript, "Remove-AppxPackage ")
	deprovisionIdx := strings.Index(DefaultUninstallScript, "Remove-AppxProvisionedPackage ")
	require.NotEqual(t, -1, closeIdx)
	require.NotEqual(t, -1, removeIdx)
	require.NotEqual(t, -1, deprovisionIdx)
	assert.Less(t, closeIdx, removeIdx)
	// Removing the all-users setup can clear InstallLocation, and an empty location matches every process.
	assert.Less(t, closeIdx, deprovisionIdx)
	assert.Contains(t, DefaultUninstallScript, "if (-not $p.InstallLocation) { continue }")
	assert.NotContains(t, DefaultUninstallScript, "SessionId", "uninstall closes background processes too")
	assert.Contains(t, DefaultUninstallScript, `Write-Output "Closed the open app."`)
}

func TestDefaultInstallScriptClearsFailedQueueItemBeforeInstall(t *testing.T) {
	cancelIdx := strings.Index(DefaultInstallScript, "$manager.Cancel($storeId)")
	startIdx := strings.Index(DefaultInstallScript, "StartProductInstallAsync")
	require.NotEqual(t, -1, cancelIdx)
	require.NotEqual(t, -1, startIdx)
	assert.Less(t, cancelIdx, startIdx)
	// Only the item for this app, and only in a failed state; an install in progress must be left alone.
	assert.Contains(t, DefaultInstallScript, "$manager.AppInstallItems | Where-Object { $_.ProductId -eq $storeId }")
	assert.Contains(t, DefaultInstallScript, "InstallState -in @('Error', 'Canceled')")
	assert.NotContains(t, DefaultInstallScript[:startIdx], "'Paused")
}

func TestDefaultInstallScriptExplainsMissingStoreApp(t *testing.T) {
	// 0x803FB01A as a signed int32.
	assert.Contains(t, DefaultInstallScript, "$STORE_APP_MISSING    = -2143309798 ")

	const msg = `Write-Output "The Microsoft Store app isn't installed on this host. Reinstall it, then try again. To block end users from the Microsoft Store, turn it off with a configuration profile instead of removing it."`
	branch := `elseif ($code -eq $STORE_APP_MISSING -and -not (Get-AppxPackage -AllUsers -Name Microsoft.WindowsStore)) {`
	assert.Contains(t, DefaultInstallScript, msg)

	// The message is only written when the Store app is gone, so installs that still work aren't refused up front.
	fnIdx := strings.Index(DefaultInstallScript, "function Write-ErrorMessage")
	branchIdx := strings.Index(DefaultInstallScript, branch)
	msgIdx := strings.Index(DefaultInstallScript, msg)
	require.NotEqual(t, -1, fnIdx)
	require.NotEqual(t, -1, branchIdx)
	assert.Less(t, fnIdx, branchIdx)
	assert.Less(t, branchIdx, msgIdx)
	assert.Equal(t, 1, strings.Count(DefaultInstallScript, "Microsoft.WindowsStore"))
}
