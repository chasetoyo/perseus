package handler

import "net/url"

// isHTTPURL reports whether raw is an absolute http or https URL with a host.
// The "url" binding tag accepts any scheme, including javascript: and data:, and
// a profile photo URL is later handed to clients to load.
func isHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
