package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

var releaseTagPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
var repoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

type releaseAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

func (r githubRelease) details() *releaseDetails {
	notes, cut := boundedNotes(r.Body)
	return &releaseDetails{Name: r.Name, Notes: notes, Tag: r.Tag, Page: r.HTML, Published: r.Date, Format: "markdown", Truncated: cut}
}

type githubRelease struct {
	Name       string         `json:"name"`
	Body       string         `json:"body"`
	HTML       string         `json:"html_url"`
	Date       string         `json:"published_at"`
	Tag        string         `json:"tag_name"`
	Draft      bool           `json:"draft"`
	Prerelease bool           `json:"prerelease"`
	Assets     []releaseAsset `json:"assets"`
}

type releaseRef struct {
	Repository string
	Tag        string
}

func parseReleaseURL(raw string) (releaseRef, bool, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return releaseRef{}, false, err
	}
	segments := strings.Split(strings.Trim(u.Path, "/"), "/")
	if strings.EqualFold(u.Hostname(), "github.com") && len(segments) >= 3 && segments[2] == "releases" {
		repo := segments[0] + "/" + segments[1]
		if !repoPattern.MatchString(repo) {
			return releaseRef{}, true, errors.New("invalid GitHub repository")
		}
		switch {
		case len(segments) == 3, len(segments) == 4 && segments[3] == "latest":
			return releaseRef{Repository: repo}, true, nil
		case len(segments) == 5 && segments[3] == "tag":
			return releaseRef{Repository: repo, Tag: segments[4]}, true, nil
		case len(segments) >= 4 && segments[3] == "download":
			return releaseRef{}, false, nil
		default:
			return releaseRef{}, true, errors.New("unsupported GitHub Release URL")
		}
	}
	if strings.EqualFold(u.Hostname(), "api.github.com") && len(segments) >= 5 && segments[0] == "repos" && segments[3] == "releases" {
		repo := segments[1] + "/" + segments[2]
		if !repoPattern.MatchString(repo) {
			return releaseRef{}, true, errors.New("invalid GitHub repository")
		}
		switch {
		case len(segments) == 5 && segments[4] == "latest":
			return releaseRef{Repository: repo}, true, nil
		case len(segments) == 6 && segments[4] == "tags":
			return releaseRef{Repository: repo, Tag: segments[5]}, true, nil
		default:
			return releaseRef{}, true, errors.New("unsupported GitHub Release API URL")
		}
	}
	return releaseRef{}, false, nil
}

func fetchGitHubRelease(ctx context.Context, ref releaseRef, params taskParams, core map[string]any, policy corePolicy) (releaseRef, githubRelease, error) {
	if params.TargetVersion != "" {
		if ref.Tag != "" && strings.TrimPrefix(strings.ToLower(ref.Tag), "v") != strings.TrimPrefix(strings.ToLower(params.TargetVersion), "v") {
			return releaseRef{}, githubRelease{}, errors.New("target_version conflicts with Release URL")
		}
		ref.Tag = params.TargetVersion
	}
	suffix := "latest"
	if ref.Tag != "" {
		if !releaseTagPattern.MatchString(ref.Tag) {
			return releaseRef{}, githubRelease{}, errors.New("invalid Release tag")
		}
		suffix = "tags/" + url.PathEscape(ref.Tag)
	}
	apiURL := "https://api.github.com/repos/" + ref.Repository + "/releases/" + suffix
	apiHosts := append(append([]any(nil), policy.Hosts...), "api.github.com")
	client, err := metadataClientFactory(core, apiHosts)
	if err != nil {
		return releaseRef{}, githubRelease{}, err
	}
	defer client.CloseIdleConnections()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("GitHub API redirect rejected") }
	req, err := http.NewRequestWithContext(ctx, "GET", apiURL, nil)
	if err != nil {
		return releaseRef{}, githubRelease{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", policy.Agent)
	resp, err := client.Do(req)
	if err != nil {
		return releaseRef{}, githubRelease{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return releaseRef{}, githubRelease{}, responseError(resp)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024+1))
	if err != nil {
		return releaseRef{}, githubRelease{}, err
	}
	if len(body) > 2*1024*1024 {
		return releaseRef{}, githubRelease{}, errors.New("GitHub API response too large")
	}
	var release githubRelease
	if err = json.Unmarshal(body, &release); err != nil {
		return releaseRef{}, githubRelease{}, err
	}
	if release.Draft {
		return releaseRef{}, githubRelease{}, errors.New("draft Release is ineligible")
	}
	if ref.Tag == "" && release.Prerelease {
		return releaseRef{}, githubRelease{}, errors.New("prerelease is ineligible for latest")
	}
	return ref, release, nil
}

func resolveGitHubRelease(ctx context.Context, ref releaseRef, params taskParams, core map[string]any, policy corePolicy) (resourceInfo, error) {
	ref, release, err := fetchGitHubRelease(ctx, ref, params, core, policy)
	if err != nil {
		return resourceInfo{}, err
	}
	return selectGitHubAsset(ctx, ref, release, params, core, policy)
}

func selectGitHubAsset(ctx context.Context, ref releaseRef, release githubRelease, params taskParams, core map[string]any, policy corePolicy) (resourceInfo, error) {
	var err error
	var candidates []releaseAsset
	for _, a := range release.Assets {
		lower := strings.ToLower(a.Name)
		if strings.HasSuffix(lower, ".sha256") || strings.HasSuffix(lower, ".sig") || strings.HasSuffix(lower, ".asc") {
			continue
		}
		if params.AssetPattern != "" {
			matched, err := filepath.Match(params.AssetPattern, a.Name)
			if err != nil {
				return resourceInfo{}, err
			}
			if !matched {
				continue
			}
		}
		if err := validResourceName(a.Name, policy); err != nil {
			continue
		}
		candidates = append(candidates, a)
	}
	if len(candidates) == 0 {
		return resourceInfo{}, errors.New("no eligible Release asset")
	}
	if len(candidates) > 1 {
		return resourceInfo{}, errors.New("ambiguous Release assets; set asset_pattern")
	}
	chosen := candidates[0]
	if chosen.Size <= 0 || chosen.Size > policy.MaxSize {
		return resourceInfo{}, errors.New("invalid Release asset size")
	}
	if err = safeURLPolicy(chosen.URL, policy.Hosts, policy.HTTPS, policy.AllowPrivate); err != nil {
		return resourceInfo{}, err
	}
	digest := params.ExpectedSHA256
	var sidecars, exact []releaseAsset
	for _, a := range release.Assets {
		if strings.EqualFold(a.Name, chosen.Name+".sha256") {
			exact = append(exact, a)
		}
		if strings.HasSuffix(strings.ToLower(a.Name), ".sha256") {
			sidecars = append(sidecars, a)
		}
	}
	if len(exact) > 0 {
		sidecars = exact
	}
	if len(sidecars) > 1 {
		return resourceInfo{}, errors.New("ambiguous SHA-256 sidecars")
	}
	if len(sidecars) == 1 {
		side := sidecars[0]
		sideURL, parseErr := url.Parse(side.URL)
		if parseErr != nil {
			return resourceInfo{}, errors.New("SHA-256 sidecar URL is invalid")
		}
		prefix := "/" + ref.Repository + "/releases/download/"
		remainder := strings.TrimPrefix(sideURL.Path, prefix)
		parts := strings.Split(remainder, "/")
		if !strings.EqualFold(sideURL.Hostname(), "github.com") || !strings.HasPrefix(sideURL.Path, prefix) || len(parts) != 2 || parts[0] != release.Tag || path.Base(sideURL.Path) != side.Name {
			return resourceInfo{}, errors.New("SHA-256 sidecar is not from this GitHub Release")
		}
		if err = safeURLPolicy(side.URL, policy.Hosts, policy.HTTPS, policy.AllowPrivate); err != nil {
			return resourceInfo{}, err
		}
		raw, err := fetchContext(ctx, side.URL, policy.Hosts, 64*1024, core)
		if err != nil {
			return resourceInfo{}, err
		}
		sideDigest, parseErr := parseSHA256Sidecar(raw, chosen.Name)
		if parseErr != nil {
			return resourceInfo{}, parseErr
		}
		if digest != "" && !strings.EqualFold(digest, sideDigest) {
			return resourceInfo{}, errors.New("explicit and sidecar SHA-256 disagree")
		}
		digest = sideDigest
	}
	if err = validateExpectedHash(digest, policy.SHARequired); err != nil {
		return resourceInfo{}, err
	}
	name := chosen.Name
	if params.Filename != "" {
		name = params.Filename
	}
	if err = validResourceName(name, policy); err != nil {
		return resourceInfo{}, err
	}
	tag := strings.TrimPrefix(strings.TrimPrefix(release.Tag, "v"), "V")
	source := "computed"
	if digest != "" {
		source = "sidecar"
	}
	if params.ExpectedSHA256 != "" {
		source = "explicit"
	}
	return resourceInfo{Release: release.details(), HashSource: source, Name: name, URL: chosen.URL, Size: chosen.Size, ExpectedSHA256: strings.ToLower(digest), Source: "github_release", Version: tag}, nil
}

func parseSHA256Sidecar(raw []byte, name string) (string, error) {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	var nonempty []string
	for _, line := range lines {
		if line = strings.TrimSpace(line); line != "" {
			nonempty = append(nonempty, line)
		}
	}
	if len(nonempty) == 0 {
		return "", errors.New("empty SHA-256 sidecar")
	}
	if len(nonempty) >= 2 && nonempty[0] == "SHA256 hash of "+name+":" {
		if len(nonempty) > 3 || len(nonempty) == 3 && nonempty[2] != "CertUtil: -hashfile command completed successfully." {
			return "", errors.New("invalid CertUtil sidecar footer")
		}
		if err := validateExpectedHash(nonempty[1], true); err != nil {
			return "", err
		}
		return nonempty[1], nil
	}
	if len(nonempty) != 1 {
		return "", errors.New("invalid SHA-256 sidecar lines")
	}
	fields := strings.Fields(nonempty[0])
	if len(fields) < 1 || len(fields) > 2 {
		return "", errors.New("invalid SHA-256 sidecar")
	}
	if err := validateExpectedHash(fields[0], true); err != nil {
		return "", err
	}
	if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") != name {
		return "", errors.New("SHA-256 sidecar names a different asset")
	}
	return fields[0], nil
}
