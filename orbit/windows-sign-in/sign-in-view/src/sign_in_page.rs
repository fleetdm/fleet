//! Which page the view loads for fleetd's configuration. Plain functions, so the tests also run off Windows.

/// The sign-in page's query parameter for Fleet's sign-in error (fleet.WindowsZeroTouchSignInErrorParam).
const SIGN_IN_ERROR_PARAM: &str = "sign_in_error";

/// Whether two links are the same sign-in page: equal except for the sign-in error.
pub fn same_sign_in_page(a: &str, b: &str) -> bool {
    !a.is_empty() && !b.is_empty() && without_sign_in_error(a) == without_sign_in_error(b)
}

fn without_sign_in_error(url: &str) -> (String, Vec<&str>) {
    let url = url.split_once('#').map_or(url, |(u, _)| u);
    let (base, query) = url.split_once('?').unwrap_or((url, ""));
    let mut params: Vec<&str> = query
        .split('&')
        .filter(|p| !p.is_empty() && p.split_once('=').map_or(*p, |(k, _)| k) != SIGN_IN_ERROR_PARAM)
        .collect();
    params.sort_unstable();
    (canonical(base), params)
}

/// url with its scheme and host in lowercase and without a default port, as WebView2 reports a page's address. Fleet
/// doesn't normalize its URL's case, and the view compares links and origins as text.
pub fn canonical_url(url: &str) -> String {
    let end = url.find(['?', '#']).unwrap_or(url.len());
    format!("{}{}", canonical(&url[..end]), &url[end..])
}

/// The scheme and host in lowercase, without a default port, and "/" for an empty path, as WebView2 reports a page's address.
fn canonical(base: &str) -> String {
    let Some((scheme, rest)) = base.split_once("://") else {
        return base.to_string();
    };
    let scheme = scheme.to_ascii_lowercase();
    let (authority, path) = rest.split_at(rest.find('/').unwrap_or(rest.len()));
    let mut authority = authority.to_ascii_lowercase();
    let default_port = match scheme.as_str() {
        "https" => ":443",
        "http" => ":80",
        _ => "",
    };
    if !default_port.is_empty() && authority.ends_with(default_port) {
        authority.truncate(authority.len() - default_port.len());
    }
    format!("{scheme}://{authority}{}", if path.is_empty() { "/" } else { path })
}

/// The page to load, or None to keep the one shown. `url` is fleetd's page, which it keeps when only the sign-in error
/// changes, since the end user may be signing in at the IdP. While the view is still on that sign-in page, with no
/// navigation under way, it loads `latest_url` instead, so the error it shows is current. It does the same for its first
/// page, since nobody is at the IdP from a view that hasn't loaded one.
pub fn next_page<'a>(url: &'a str, latest_url: &'a str, current: &str, page: &str, navigating: bool) -> Option<&'a str> {
    let on_sign_in_page = !navigating && same_sign_in_page(page, current);
    let want = if (on_sign_in_page || current.is_empty()) && !latest_url.is_empty() {
        latest_url
    } else {
        url
    };
    if want.is_empty() || want == current || (!on_sign_in_page && same_sign_in_page(want, current)) {
        return None;
    }
    Some(want)
}

#[cfg(test)]
mod tests {
    use super::*;

    const START: &str = "https://fleet.example.com/mdm/sso?host_uuid=abc&initiator=setup_experience&sign_in_token=one";
    const IDP: &str = "https://idp.example.com/sso/saml?SAMLRequest=x";

    fn with_error(error: &str) -> String {
        format!("{START}&sign_in_error={error}")
    }

    #[test]
    fn same_page() {
        assert!(same_sign_in_page(START, &with_error("idp_unavailable")));
        assert!(same_sign_in_page(&with_error("idp_unavailable"), &with_error("idp_not_configured")));
        assert!(same_sign_in_page(
            "https://fleet.example.com/mdm/sso?sign_in_token=one&host_uuid=abc&initiator=setup_experience#x",
            START
        ));
        let other_token = START.replace("sign_in_token=one", "sign_in_token=two");
        assert!(!same_sign_in_page(START, &other_token));
        assert!(!same_sign_in_page(START, &START.replace("/mdm/sso", "/mdm/sso/callback")));
        assert!(!same_sign_in_page(START, &START.replace("fleet.example.com", "evil.example")));
        assert!(!same_sign_in_page(START, IDP));
        assert!(same_sign_in_page(
            "HTTPS://Fleet.Example.com:443/mdm/sso?host_uuid=abc&initiator=setup_experience&sign_in_token=one",
            START
        ));
        assert!(same_sign_in_page("https://fleet.example.com?x=1", "https://fleet.example.com/?x=1"));
        assert!(!same_sign_in_page(
            START,
            &START.replace("fleet.example.com", "fleet.example.com:8443")
        ));
        assert!(
            !same_sign_in_page(START, &START.replace("/mdm/sso", "/MDM/sso")),
            "paths are case-sensitive"
        );
        assert!(!same_sign_in_page("", ""));
        assert!(!same_sign_in_page(START, ""));
    }

    #[test]
    fn canonical_links() {
        assert_eq!(
            canonical_url("HTTPS://Fleet.Example.com:443/mdm/sso?Host_UUID=ABC#X"),
            "https://fleet.example.com/mdm/sso?Host_UUID=ABC#X"
        );
        assert_eq!(canonical_url("https://fleet.example.com?x=1"), "https://fleet.example.com/?x=1");
        assert_eq!(
            canonical_url("https://fleet.example.com:8443/a"),
            "https://fleet.example.com:8443/a"
        );
        assert_eq!(canonical_url("http://fleet.example.com:80/a"), "http://fleet.example.com/a");
        assert_eq!(canonical_url(START), START);
        assert_eq!(canonical_url(""), "");
    }

    #[test]
    fn next() {
        let a = with_error("idp_unavailable");
        let other_token = START.replace("sign_in_token=one", "sign_in_token=two");
        for (name, url, latest, current, page, navigating, want) in [
            ("first page", START, "", "", "", false, Some(START)),
            (
                "first page after a restart, with an older error kept",
                a.as_str(),
                START,
                "",
                "",
                false,
                Some(START),
            ),
            ("shown already", START, START, START, START, false, None),
            (
                "error cleared, on Fleet's page",
                a.as_str(),
                START,
                a.as_str(),
                a.as_str(),
                false,
                Some(START),
            ),
            (
                "error set, on Fleet's page",
                START,
                a.as_str(),
                START,
                START,
                false,
                Some(a.as_str()),
            ),
            ("error changed, at the IdP", a.as_str(), START, a.as_str(), IDP, false, None),
            (
                "error changed, leaving Fleet's page",
                a.as_str(),
                START,
                a.as_str(),
                a.as_str(),
                true,
                None,
            ),
            ("back at the IdP after the swap", a.as_str(), a.as_str(), START, IDP, false, None),
            (
                "on the callback page",
                a.as_str(),
                START,
                a.as_str(),
                "https://fleet.example.com/mdm/sso/callback",
                false,
                None,
            ),
            (
                "an older fleetd, no latest link",
                a.as_str(),
                "",
                a.as_str(),
                a.as_str(),
                false,
                None,
            ),
            (
                "a new sign-in link, at the IdP",
                other_token.as_str(),
                other_token.as_str(),
                START,
                IDP,
                false,
                Some(other_token.as_str()),
            ),
            ("no page yet", "", "", "", "", false, None),
        ] {
            assert_eq!(next_page(url, latest, current, page, navigating), want, "{name}");
        }
    }
}
