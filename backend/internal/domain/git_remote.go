package domain

import (
	"net/url"
	"regexp"
	"strings"
)

var gitPorts = map[string]string{
	"http": "80", "https": "443", "ssh": "22", "git": "9418", "git+ssh": "22", "ssh+git": "22",
}

var (
	scpLike      = regexp.MustCompile(`^(?:[^@/\s]+@)?([^:/\s]+):(.+)$`)
	windowsDrive = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
	slashes      = regexp.MustCompile(`/+`)
)

// NormalizeGitRemote reduces every spelling of a remote to one identity,
// https://<host>[:port]/<lower-cased path without .git>, so a project alias is
// the same whether the repository was cloned over SSH or HTTPS.
func NormalizeGitRemote(input string) (string, error) {
	raw := strings.TrimSpace(input)
	if raw == "" {
		return "", InvalidGitRemote(input, "URL is empty")
	}
	if windowsDrive.MatchString(raw) || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "./") ||
		strings.HasPrefix(raw, "../") || strings.HasPrefix(raw, "~") {
		return "", InvalidGitRemote(input, "local paths are not remote URLs")
	}

	var host, path, port string
	if strings.Contains(raw, "://") {
		parsed, err := url.Parse(raw)
		if err != nil {
			return "", InvalidGitRemote(input, "malformed URL")
		}
		scheme := strings.ToLower(parsed.Scheme)
		defaultPort, ok := gitPorts[scheme]
		if !ok {
			return "", InvalidGitRemote(input, "unsupported scheme "+quote(scheme))
		}
		if parsed.Hostname() == "" {
			return "", InvalidGitRemote(input, "host is missing")
		}
		host, path = parsed.Hostname(), parsed.EscapedPath()
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		if parsed.Port() != defaultPort {
			port = parsed.Port()
		}
	} else {
		match := scpLike.FindStringSubmatch(raw)
		if match == nil {
			return "", InvalidGitRemote(input, "expected a URL or scp-like host:path form")
		}
		host, path = match[1], match[2]
	}
	if strings.ContainsAny(host, "\\ \t\r\n") {
		return "", InvalidGitRemote(input, "host contains invalid characters")
	}
	if strings.Contains(path, "\\") {
		return "", InvalidGitRemote(input, "path contains a backslash")
	}

	path = strings.ToLower(slashes.ReplaceAllString(strings.Trim(path, "/"), "/"))
	path = strings.TrimSuffix(path, ".git")
	if path == "" {
		return "", InvalidGitRemote(input, "repository path is missing")
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return "", InvalidGitRemote(input, "repository path is not canonical")
		}
	}
	authority := strings.ToLower(host)
	if port != "" {
		authority += ":" + port
	}
	return "https://" + authority + "/" + path, nil
}
