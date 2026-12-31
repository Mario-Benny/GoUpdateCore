package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

type releaseDetails struct {
	Name      string `json:"release_name"`
	Tag       string `json:"release_tag"`
	Notes     string `json:"release_notes"`
	Published string `json:"published_at"`
	Page      string `json:"release_url"`
	Format    string `json:"notes_format"`
	Verified  bool   `json:"notes_verified"`
	Truncated bool   `json:"notes_truncated"`
}

func boundedNotes(s string) (string, bool) {
	if len(s) <= 65536 {
		return s, false
	}
	s = s[:65536]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s, true
}

type resourceInfo struct {
	Release        *releaseDetails `json:"release,omitempty"`
	HashSource     string          `json:"hash_source"`
	Signed         bool            `json:"signature_verified"`
	Key            string          `json:"trusted_key_id,omitempty"`
	Name           string          `json:"filename"`
	URL            string          `json:"url"`
	Size           int64           `json:"size"`
	ExpectedSHA256 string          `json:"expected_sha256,omitempty"`
	Source         string          `json:"source"`
	Version        string          `json:"version,omitempty"`
}

var metadataClientFactory = secureClient
var contentRangeTotal = regexp.MustCompile(`^bytes [0-9]+-[0-9]+/([0-9]+)$`)

func fetchContext(ctx context.Context, raw string, hosts []any, limit int64, core map[string]any) ([]byte, error) {
	policy, err := parsePolicy(core)
	if err != nil {
		return nil, err
	}
	if err = safeURLPolicy(raw, hosts, policy.HTTPS, policy.AllowPrivate); err != nil {
		return nil, err
	}
	client, err := metadataClientFactory(core, hosts)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errNetwork, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, responseError(resp)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errNetwork, err)
	}
	if int64(len(body)) > limit {
		return nil, inputErr("response too large")
	}
	return body, nil
}

func resolveResource(ctx context.Context, params taskParams, core map[string]any, policy corePolicy) (resourceInfo, error) {
	if params.URL == "" && params.ManifestURL == "" {
		return resourceInfo{}, inputErr("URL or manifest_url required")
	}
	if params.URL == "" {
		return resolveManifest(ctx, params, core, policy)
	}
	if releaseRef, ok, err := parseReleaseURL(params.URL); err != nil {
		return resourceInfo{}, err
	} else if ok {
		return resolveGitHubRelease(ctx, releaseRef, params, core, policy)
	}
	if err := safeURLPolicy(params.URL, policy.Hosts, policy.HTTPS, policy.AllowPrivate); err != nil {
		return resourceInfo{}, err
	}
	var disposition string
	size, err := probeSize(ctx, params.URL, core, policy, &disposition)
	if err != nil {
		return resourceInfo{}, err
	}
	parsed, _ := url.Parse(params.URL)
	name := params.Filename
	if name == "" {
		if disposition != "" {
			_, m, e := mime.ParseMediaType(disposition)
			if e != nil {
				return resourceInfo{}, inputErr("invalid Content-Disposition")
			}
			name = m["filename"]
		}
		if name == "" {
			name, err = url.PathUnescape(path.Base(parsed.EscapedPath()))
		}
		if err != nil {
			return resourceInfo{}, err
		}
	}
	if err = validResourceName(name); err != nil {
		return resourceInfo{}, err
	}
	origin := "computed"
	if params.ExpectedSHA256 != "" {
		origin = "explicit"
	} else if policy.Sidecar {
		side := *parsed
		side.Path += ".sha256"
		side.RawPath = ""
		raw, e := fetchContext(ctx, side.String(), policy.Hosts, 65536, core)
		var he *httpFailure
		if e == nil {
			params.ExpectedSHA256, e = parseSHA256Sidecar(raw, path.Base(parsed.Path))
			if e != nil {
				return resourceInfo{}, e
			}
			origin = "sidecar"
		} else if policy.SHARequired || !errors.As(e, &he) || he.status != 404 {
			return resourceInfo{}, e
		}
	}
	if err = validateExpectedHash(params.ExpectedSHA256, policy.SHARequired); err != nil {
		return resourceInfo{}, err
	}
	return resourceInfo{Name: name, URL: params.URL, Size: size, ExpectedSHA256: strings.ToLower(params.ExpectedSHA256), HashSource: origin, Source: "direct", Version: params.TargetVersion}, nil
}

func probeSize(ctx context.Context, raw string, core map[string]any, policy corePolicy, disp ...*string) (int64, error) {
	client, err := metadataClientFactory(core, policy.Hosts)
	if err != nil {
		return 0, err
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, "HEAD", raw, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err == nil {
		resp.Body.Close()
		if len(disp) > 0 && resp.StatusCode == 200 {
			*disp[0] = resp.Header.Get("Content-Disposition")
		}
		if resp.StatusCode == 200 && resp.ContentLength > 0 && resp.ContentLength <= policy.MaxSize {
			return resp.ContentLength, nil
		}
		if resp.StatusCode == 200 && resp.ContentLength > policy.MaxSize {
			return 0, inputErr("resource exceeds max_file_size_mb")
		}
	}
	req, err = http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Range", "bytes=0-0")
	req.Header.Set("Accept-Encoding", "identity")
	resp, err = client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", errNetwork, err)
	}
	defer resp.Body.Close()
	if len(disp) > 0 && resp.Header.Get("Content-Disposition") != "" {
		*disp[0] = resp.Header.Get("Content-Disposition")
	}
	var size int64
	if resp.StatusCode == 206 {
		match := contentRangeTotal.FindStringSubmatch(resp.Header.Get("Content-Range"))
		if len(match) != 2 {
			return 0, tagErr(errVerification, "invalid Content-Range in size probe")
		}
		size, err = strconv.ParseInt(match[1], 10, 64)
		if err != nil {
			return 0, err
		}
	}
	if resp.StatusCode == 200 {
		size = resp.ContentLength
		if size < 0 {
			return -1, nil
		}
	}
	if resp.StatusCode != 200 && resp.StatusCode != 206 {
		return 0, responseError(resp)
	}
	if size <= 0 || size > policy.MaxSize {
		return 0, inputErr("invalid or oversized resource length")
	}
	return size, nil
}

func resolveManifest(ctx context.Context, params taskParams, core map[string]any, policy corePolicy) (resourceInfo, error) {
	raw, err := fetchContext(ctx, params.ManifestURL, policy.Hosts, 256*1024, core)
	if err != nil {
		return resourceInfo{}, err
	}
	var doc map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err = decoder.Decode(&doc); err != nil {
		return resourceInfo{}, err
	}
	if !json.Valid(raw) || !utf8.Valid(raw) {
		return resourceInfo{}, inputErr("invalid manifest JSON")
	}
	if fmt.Sprint(doc["schema_version"]) != "1" {
		return resourceInfo{}, inputErr("invalid manifest schema")
	}
	rawSig, present := doc["signature"]
	sig, hasSig := rawSig.(map[string]any)
	if present && !hasSig {
		return resourceInfo{}, tagErr(errSignature, "invalid signature metadata")
	}
	if policy.SignatureRequired && !hasSig {
		return resourceInfo{}, tagErr(errSignature, "manifest signature required")
	}
	if hasSig {
		keys := params.TrustedManifestKeys
		pub, errPub := base64.StdEncoding.DecodeString(str(keys, str(sig, "key_id")))
		signature, errSig := base64.StdEncoding.DecodeString(str(sig, "value"))
		if errPub != nil || errSig != nil || str(sig, "algorithm") != "ed25519" || len(pub) != ed25519.PublicKeySize || len(signature) != ed25519.SignatureSize {
			return resourceInfo{}, tagErr(errSignature, "invalid signature metadata")
		}
		delete(doc, "signature")
		canonical, err := canonicalManifest(doc)
		if err != nil {
			return resourceInfo{}, err
		}
		if !ed25519.Verify(pub, canonical, signature) {
			return resourceInfo{}, tagErr(errSignature, "manifest signature invalid")
		}
	}
	item := section(doc, "installer")
	name := str(item, "name")
	if params.Filename != "" {
		name = params.Filename
	}
	if err = validResourceName(name); err != nil {
		return resourceInfo{}, err
	}
	sourceURL := str(item, "url")
	if err = safeURLPolicy(sourceURL, policy.Hosts, policy.HTTPS, policy.AllowPrivate); err != nil {
		return resourceInfo{}, err
	}
	size, ok := number(item["size"])
	if !ok || size <= 0 || size > policy.MaxSize {
		return resourceInfo{}, inputErr("invalid manifest asset size")
	}
	hash := str(item, "sha256")
	if params.ExpectedSHA256 != "" {
		if hash != "" && !strings.EqualFold(hash, params.ExpectedSHA256) {
			return resourceInfo{}, inputErr("manifest and explicit SHA-256 disagree")
		}
		hash = params.ExpectedSHA256
	}
	if err = validateExpectedHash(hash, policy.SHARequired); err != nil {
		return resourceInfo{}, err
	}
	notes, truncated := boundedNotes(str(doc, "release_notes"))
	source := "computed"
	if hash != "" {
		source = "manifest"
	}
	if params.ExpectedSHA256 != "" {
		source = "explicit"
	}
	if hasSig {
		tracing(ctx).emit("VERIFICATION_PASSED", "signature=ed25519")
	}
	return resourceInfo{HashSource: source, Signed: hasSig, Key: str(sig, "key_id"), Release: &releaseDetails{Notes: notes, Truncated: truncated, Format: "plain", Verified: hasSig && notes != ""}, Name: name, URL: sourceURL, Size: size, ExpectedSHA256: strings.ToLower(hash), Source: "manifest", Version: str(doc, "version")}, nil
}

func validateExpectedHash(hash string, required bool) error {
	if hash == "" {
		if required {
			return inputErr("expected SHA-256 required")
		}
		return nil
	}
	decoded, err := hex.DecodeString(hash)
	if err != nil || len(decoded) != sha256.Size {
		return inputErr("invalid expected SHA-256")
	}
	return nil
}
