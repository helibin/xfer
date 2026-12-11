package service

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/regclient/regclient"
	regconfig "github.com/regclient/regclient/config"
	"github.com/regclient/regclient/scheme"
	"github.com/regclient/regclient/scheme/reg"
	"github.com/regclient/regclient/types/descriptor"
	"github.com/regclient/regclient/types/errs"
	"github.com/regclient/regclient/types/manifest"
	"github.com/regclient/regclient/types/ref"
	"github.com/regclient/regclient/types/warning"

	"registry-sync/internal/config"
)

type failure struct {
	code  string
	retry bool
	after time.Duration
}

func (f failure) Error() string { return f.code }

var (
	missing  = failure{code: "not_found"}
	blocked  = failure{code: "registry_endpoint_blocked"}
	invalid  = failure{code: "invalid_registry_data"}
	external = failure{code: "unsupported_external_layer"}
	mismatch = failure{code: "digest_mismatch"}
	storage  = failure{code: "storage_unavailable", retry: true}
)

func problem(err error) failure {
	var f failure
	switch {
	case errors.As(err, &f):
		return f
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), errors.Is(err, errs.ErrCanceled):
		return failure{code: "timeout", retry: true}
	case errors.Is(err, errs.ErrHTTPUnauthorized), errors.Is(err, errs.ErrNoNewChallenge), errors.Is(err, errs.ErrEmptyChallenge):
		return failure{code: "registry_unauthorized"}
	case errors.Is(err, errs.ErrNotFound):
		return missing
	case errors.Is(err, errs.ErrDigestMismatch), errors.Is(err, errs.ErrMismatch):
		return mismatch
	case errors.Is(err, errs.ErrUnsupportedMediaType), errors.Is(err, errs.ErrSizeLimitExceeded), errors.Is(err, errs.ErrParsingFailed), errors.Is(err, errs.ErrInvalidReference):
		return invalid
	default:
		return failure{code: "registry_unavailable", retry: true}
	}
}

type registry struct {
	timeout       time.Duration
	host          string
	protocol      string
	rc, publisher *regclient.RegClient
	transport     *http.Transport
}

type traceKey struct{}
type requestTrace struct {
	blobUpload bool
	forbidden  bool
	status     int
	after      time.Duration
	page       bool
	links      []string
	publish    bool
	sent       bool
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type timedBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b timedBody) Close() error { defer b.cancel(); return b.ReadCloser.Close() }

func newRegistry(cfg config.Registry, timeout time.Duration) (*registry, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if cfg.CAFile != "" {
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, errors.New("registry_ca_unavailable")
		}
		roots, err := x509.SystemCertPool()
		if err != nil || !roots.AppendCertsFromPEM(pem) {
			return nil, errors.New("invalid_registry_ca")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	server := &registry{host: cfg.Host, protocol: "https", transport: transport, timeout: timeout}
	host := regconfig.HostNewName(cfg.Host)
	host.RepoAuth = true
	host.User, host.Pass = os.Getenv(cfg.UsernameEnv), os.Getenv(cfg.PasswordEnv)
	if cfg.PlainHTTP {
		host.TLS = regconfig.TLSDisabled
		server.protocol = "http"
	}
	allowed := make(map[string]bool)
	for _, name := range cfg.AllowedHosts {
		allowed[strings.ToLower(name)] = true
	}
	base := strings.ToLower(cfg.Host)
	allowedURL := func(u *url.URL) bool {
		return u.User == nil && ((strings.EqualFold(u.Host, base) && u.Scheme == server.protocol) ||
			(u.Scheme == "https" && allowed[strings.ToLower(u.Host)]))
	}
	client := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if !allowedURL(req.URL) {
				return blocked
			}
			if t, _ := req.Context().Value(traceKey{}).(*requestTrace); t != nil && (t.publish || t.page) {
				return blocked
			}
			if !strings.EqualFold(via[0].URL.Host, req.URL.Host) {
				req.Header.Del("Authorization")
				req.Header.Del("Cookie")
			}
			return nil
		},
		Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
			if !allowedURL(req.URL) {
				return nil, blocked
			}
			t, _ := req.Context().Value(traceKey{}).(*requestTrace)
			if t != nil && t.publish && req.Method == http.MethodPut {
				if t.sent && t.status != http.StatusUnauthorized {
					return nil, failure{code: "publish_result_unknown", retry: true}
				}
				t.sent, t.status = true, 0
			}
			if !strings.EqualFold(base, req.URL.Host) && t != nil {
				req = req.Clone(req.Context())
				req.Header.Del("Authorization")
				req.Header.Del("Cookie")
			}
			// The SDK's token request does not inherit the operation context.
			var cancel context.CancelFunc
			if _, ok := req.Context().Deadline(); !ok {
				var ctx context.Context
				ctx, cancel = context.WithTimeout(req.Context(), min(timeout, 10*time.Second))
				req = req.WithContext(ctx)
			}
			res, err := transport.RoundTrip(req)
			if err != nil {
				if cancel != nil {
					cancel()
				}
				return nil, err
			}
			if cancel != nil {
				res.Body = timedBody{res.Body, cancel}
			}
			if t != nil && !(t.blobUpload && req.Method == http.MethodDelete) {
				t.forbidden = t.forbidden || (t.blobUpload && res.StatusCode == http.StatusForbidden)
				t.status, t.after = res.StatusCode, retryAfter(res.Header.Get("Retry-After"))
				res.Header.Del("Retry-After") // Retry at the queue layer with a bounded delay.
				if t.page {
					t.links = res.Header.Values("Link")
					res.Header.Del("Link") // Keep the SDK from issuing the next page internally.
				}
			}
			return res, nil
		}),
	}
	newClient := func() *regclient.RegClient {
		return regclient.New(regclient.WithConfigHost(*host), regclient.WithRetryLimit(1),
			regclient.WithRegOpts(reg.WithHTTPClient(client)), regclient.WithSlog(slog.New(slog.NewTextHandler(io.Discard, nil))))
	}
	server.rc, server.publisher = newClient(), newClient()
	return server, nil
}

func retryAfter(raw string) time.Duration {
	if sec, err := strconv.ParseInt(raw, 10, 32); err == nil && sec > 0 {
		return time.Duration(sec) * time.Second
	}
	if date, err := http.ParseTime(raw); err == nil {
		return max(0, time.Until(date))
	}
	return 0
}

func traced(ctx context.Context, t *requestTrace) context.Context {
	return warning.NewContext(context.WithValue(ctx, traceKey{}, t), &warning.Warning{})
}

func (t requestTrace) failure(err error) error {
	if err == nil {
		return nil
	}
	var f failure
	if errors.As(err, &f) {
		return f
	}
	if t.forbidden {
		return failure{code: "registry_forbidden"}
	}
	switch t.status {
	case 401:
		return failure{code: "registry_unauthorized"}
	case 403:
		return failure{code: "registry_forbidden"}
	case 404:
		return missing
	case 429:
		return failure{code: "registry_rate_limit", retry: true, after: t.after}
	case 507:
		return failure{code: "registry_insufficient_storage", retry: true, after: t.after}
	case 408:
		return failure{code: "timeout", retry: true, after: t.after}
	case 413:
		return failure{code: "registry_payload_too_large"}
	}
	if t.status >= 500 {
		return failure{code: "registry_unavailable", retry: true, after: t.after}
	}
	if t.status >= 400 {
		return failure{code: "registry_rejected_request"}
	}
	return problem(err)
}

func (r *registry) reference(repo, tag string) (ref.Ref, error) {
	rf, err := ref.New(r.host + "/" + repo + ":" + tag)
	if err != nil || rf.Registry != r.host || rf.Repository != repo || rf.Tag != tag {
		return ref.Ref{}, invalid
	}
	return rf, nil
}

func (r *registry) head(ctx context.Context, rf ref.Ref) (string, error) {
	t := &requestTrace{}
	m, err := r.rc.ManifestHead(traced(ctx, t), rf, regclient.WithManifestRequireDigest())
	if err != nil {
		return "", t.failure(err)
	}
	d := m.GetDescriptor().Digest
	if d.Validate() != nil {
		return "", invalid
	}
	return d.String(), nil
}

func (r *registry) get(ctx context.Context, rf ref.Ref) (manifest.Manifest, error) {
	t := &requestTrace{}
	m, err := r.rc.ManifestGet(traced(ctx, t), rf)
	if err != nil {
		return nil, t.failure(err)
	}
	if m.GetDescriptor().Digest.String() != rf.Digest {
		return nil, mismatch
	}
	return m, nil
}

func (r *registry) put(ctx context.Context, rf ref.Ref, m manifest.Manifest) (bool, error) {
	t := &requestTrace{publish: rf.Tag != ""}
	client := r.rc
	if t.publish {
		client = r.publisher
	}
	err := client.ManifestPut(traced(ctx, t), rf, m)
	// Timeouts and server failures can arrive after a durable remote write.
	unknown := err != nil && t.sent && (t.status == 0 || t.status == 408 || t.status >= 500 || (t.status >= 200 && t.status < 300))
	return unknown, t.failure(err)
}

func (r *registry) blobHead(ctx context.Context, rf ref.Ref, d descriptor.Descriptor) error {
	t := &requestTrace{}
	b, err := r.rc.BlobHead(traced(ctx, t), rf, d)
	if err != nil {
		return t.failure(err)
	}
	defer b.Close()
	if b.GetDescriptor().Digest != d.Digest || b.GetDescriptor().Size != d.Size {
		return mismatch
	}
	return nil
}

func copyBlob(ctx context.Context, src *registry, sr ref.Ref, dst *registry, tr ref.Ref, d descriptor.Descriptor) error {
	if err := dst.blobHead(ctx, tr, d); err != nil && !errors.Is(err, missing) && !errors.Is(err, mismatch) {
		return err
	} else if err == nil {
		return nil
	}
	get := &requestTrace{}
	b, err := src.rc.BlobGet(traced(ctx, get), sr, d)
	if err != nil {
		return get.failure(err)
	}
	defer b.Close()
	put := &requestTrace{blobUpload: true}
	uploaded, err := dst.rc.BlobPut(traced(ctx, put), tr, d, b)
	if err != nil {
		return put.failure(err)
	}
	if uploaded.Digest != d.Digest || uploaded.Size != d.Size {
		return mismatch
	}
	return dst.blobHead(ctx, tr, d)
}

type imageNode struct {
	manifest manifest.Manifest
	blobs    []descriptor.Descriptor
}

// graph walks the immutable index before any upload, returning children before parents.
func (r *registry) graph(ctx context.Context, root ref.Ref) ([]imageNode, error) {
	var nodes []imageNode
	seen := make(map[string]bool)
	var walk func(ref.Ref, int) error
	walk = func(rf ref.Ref, depth int) error {
		if depth > 64 || len(seen) >= 10000 {
			return invalid
		}
		if seen[rf.Digest] {
			return nil
		}
		seen[rf.Digest] = true
		m, err := r.get(ctx, rf)
		if err != nil {
			return err
		}
		if len(m.GetDescriptor().URLs) != 0 {
			return external
		}
		node := imageNode{manifest: m}
		switch v := m.(type) {
		case manifest.Indexer:
			children, err := v.GetManifestList()
			if err != nil {
				return invalid
			}
			for _, child := range children {
				if len(child.URLs) != 0 {
					return external
				}
				if child.Digest.Validate() != nil {
					return invalid
				}
				if err := walk(rf.SetDigest(child.Digest.String()), depth+1); err != nil {
					return err
				}
			}
		case manifest.Imager:
			conf, err := v.GetConfig()
			if err != nil {
				return invalid
			}
			layers, err := v.GetLayers()
			if err != nil {
				return invalid
			}
			node.blobs = append(layers, conf)
			for _, blob := range node.blobs {
				if len(blob.URLs) != 0 {
					return external
				}
				if blob.Digest.Validate() != nil || blob.Size < 0 {
					return invalid
				}
			}
		default:
			return invalid
		}
		nodes = append(nodes, node)
		return nil
	}
	if err := walk(root, 0); err != nil {
		return nil, err
	}
	return nodes, nil
}

func (r *registry) verify(ctx context.Context, root ref.Ref) error {
	nodes, err := r.graph(ctx, root)
	if err != nil {
		return err
	}
	for _, node := range nodes {
		for _, d := range node.blobs {
			if err := r.blobHead(ctx, root, d); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyImage(ctx context.Context, src *registry, sr ref.Ref, dst *registry, tr ref.Ref) error {
	nodes, err := src.graph(ctx, sr)
	if err != nil {
		return err
	}
	for _, node := range nodes {
		for _, d := range node.blobs {
			if err := copyBlob(ctx, src, sr, dst, tr, d); err != nil {
				return err
			}
		}
		child := tr.SetDigest(node.manifest.GetDescriptor().Digest.String())
		got, err := dst.head(ctx, child)
		if err == nil && got == child.Digest {
			continue
		}
		if err != nil && !errors.Is(err, missing) {
			return err
		}
		if _, err = dst.put(ctx, child, node.manifest); err != nil {
			return err
		}
	}
	return dst.verify(ctx, tr)
}

var nextLink = regexp.MustCompile(`(?i)<([^>]*)>\s*;\s*rel\s*=\s*(?:"next"|next)(?:\s*[,;]|\s*$)`)

func (r *registry) list(ctx context.Context, repo string, visit func(string) error) error {
	path, last, limit := "/v2/_catalog", "", 100
	var rf ref.Ref
	if repo != "" {
		var err error
		rf, err = r.reference(repo, "latest")
		if err != nil {
			return err
		}
		path = "/v2/" + repo + "/tags/list"
	}
	for {
		t := &requestTrace{page: true}
		page, cancel := context.WithTimeout(ctx, r.timeout)
		var values []string
		var err error
		if repo == "" {
			var result interface{ GetRepos() ([]string, error) }
			result, err = r.rc.RepoList(traced(page, t), r.host, scheme.WithRepoLimit(limit), scheme.WithRepoLast(last))
			if err == nil {
				values, err = result.GetRepos()
			}
		} else {
			var result interface{ GetTags() ([]string, error) }
			result, err = r.rc.TagList(traced(page, t), rf, scheme.WithTagLimit(limit), scheme.WithTagLast(last))
			if err == nil {
				values, err = result.GetTags()
			}
		}
		cancel()
		if err != nil {
			return t.failure(err)
		}
		for _, value := range values {
			if err := visit(value); err != nil {
				return err
			}
		}
		link := nextLink.FindStringSubmatch(strings.Join(t.links, ","))
		if link == nil {
			return nil
		}
		origin := &url.URL{Scheme: r.protocol, Host: r.host, Path: path}
		next, err := origin.Parse(link[1])
		if err != nil || next.User != nil || next.Host != origin.Host || next.Scheme != origin.Scheme || next.Path != path || next.Fragment != "" {
			return blocked
		}
		query, err := url.ParseQuery(next.RawQuery)
		if err != nil || query.Get("last") <= last || len(query["last"]) != 1 || len(query["n"]) > 1 {
			return invalid
		}
		for key := range query {
			if key != "n" && key != "last" {
				return invalid
			}
		}
		last = query.Get("last")
		if n := query.Get("n"); n != "" {
			limit, err = strconv.Atoi(n)
			if err != nil || limit < 1 || limit > 1000 {
				return invalid
			}
		}
	}
}
