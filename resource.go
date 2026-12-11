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
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

type resourceInfo struct {
	Name           string `json:"filename"`
	URL            string `json:"url"`
	Size           int64  `json:"size"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
	Source         string `json:"source"`
	Version        string `json:"version,omitempty"`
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
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, errors.New("response too large")
	}
	return body, nil
}

func resolveResource(ctx context.Context, params taskParams, core map[string]any, policy corePolicy) (resourceInfo, error) {
	if params.URL == "" && params.ManifestURL == "" {
		return resourceInfo{}, errors.New("URL or manifest_url required")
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
	size, err := probeSize(ctx, params.URL, core, policy)
	if err != nil {
		return resourceInfo{}, err
	}
	parsed, _ := url.Parse(params.URL)
	name := params.Filename
	if name == "" {
		name, err = url.PathUnescape(path.Base(parsed.Path))
		if err != nil {
			return resourceInfo{}, err
		}
	}
	if err = validResourceName(name, policy); err != nil {
		return resourceInfo{}, err
	}
	if err = validateExpectedHash(params.ExpectedSHA256, policy.SHARequired); err != nil {
		return resourceInfo{}, err
	}
	return resourceInfo{Name: name, URL: params.URL, Size: size, ExpectedSHA256: strings.ToLower(params.ExpectedSHA256), Source: "direct", Version: params.TargetVersion}, nil
}

func probeSize(ctx context.Context, raw string, core map[string]any, policy corePolicy) (int64, error) {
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
		if resp.StatusCode == 200 && resp.ContentLength > 0 && resp.ContentLength <= policy.MaxSize {
			return resp.ContentLength, nil
		}
		if resp.StatusCode == 200 && resp.ContentLength > policy.MaxSize {
			return 0, errors.New("resource exceeds max_file_size_mb")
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
		return 0, err
	}
	defer resp.Body.Close()
	var size int64
	if resp.StatusCode == 206 {
		match := contentRangeTotal.FindStringSubmatch(resp.Header.Get("Content-Range"))
		if len(match) != 2 {
			return 0, errors.New("invalid Content-Range in size probe")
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
		return 0, fmt.Errorf("resource metadata HTTP %d", resp.StatusCode)
	}
	if size <= 0 || size > policy.MaxSize {
		return 0, errors.New("invalid or oversized resource length")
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
	if fmt.Sprint(doc["schema_version"]) != "1" {
		return resourceInfo{}, errors.New("invalid manifest schema")
	}
	rawSig, present := doc["signature"]
	sig, hasSig := rawSig.(map[string]any)
	if present && !hasSig {
		return resourceInfo{}, errors.New("invalid signature metadata")
	}
	if policy.SignatureRequired && !hasSig {
		return resourceInfo{}, errors.New("manifest signature required")
	}
	if hasSig {
		keys := section(section(core, "security"), "trusted_manifest_keys")
		pub, errPub := base64.StdEncoding.DecodeString(str(keys, str(sig, "key_id")))
		signature, errSig := base64.StdEncoding.DecodeString(str(sig, "value"))
		if errPub != nil || errSig != nil || str(sig, "algorithm") != "ed25519" || len(pub) != ed25519.PublicKeySize || len(signature) != ed25519.SignatureSize {
			return resourceInfo{}, errors.New("invalid signature metadata")
		}
		delete(doc, "signature")
		canonical, err := canonicalManifest(doc)
		if err != nil {
			return resourceInfo{}, err
		}
		if !ed25519.Verify(pub, canonical, signature) {
			return resourceInfo{}, errors.New("manifest signature invalid")
		}
	}
	item := section(doc, "installer")
	name := str(item, "name")
	if params.Filename != "" {
		name = params.Filename
	}
	if err = validResourceName(name, policy); err != nil {
		return resourceInfo{}, err
	}
	sourceURL := str(item, "url")
	if err = safeURLPolicy(sourceURL, policy.Hosts, policy.HTTPS, policy.AllowPrivate); err != nil {
		return resourceInfo{}, err
	}
	size, ok := number(item["size"])
	if !ok || size > policy.MaxSize {
		return resourceInfo{}, errors.New("invalid manifest asset size")
	}
	hash := str(item, "sha256")
	if params.ExpectedSHA256 != "" {
		if hash != "" && !strings.EqualFold(hash, params.ExpectedSHA256) {
			return resourceInfo{}, errors.New("manifest and explicit SHA-256 disagree")
		}
		hash = params.ExpectedSHA256
	}
	if err = validateExpectedHash(hash, policy.SHARequired); err != nil {
		return resourceInfo{}, err
	}
	return resourceInfo{Name: name, URL: sourceURL, Size: size, ExpectedSHA256: strings.ToLower(hash), Source: "manifest", Version: str(doc, "version")}, nil
}

func validateExpectedHash(hash string, required bool) error {
	if hash == "" {
		if required {
			return errors.New("expected SHA-256 required")
		}
		return nil
	}
	decoded, err := hex.DecodeString(hash)
	if err != nil || len(decoded) != sha256.Size {
		return errors.New("invalid expected SHA-256")
	}
	return nil
}
