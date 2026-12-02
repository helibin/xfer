package kodo

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/qiniu-kit/xfer/apps/xfer/internal/domain"
	"github.com/qiniu/go-sdk/v7/auth"
	"github.com/qiniu/go-sdk/v7/client"
	"github.com/qiniu/go-sdk/v7/storage"
	"github.com/qiniu/go-sdk/v7/storagev2/uplog"
)

type sdk struct {
	bucket, origin string
	cred           *auth.Credentials
	upload         *storage.FormUploader
	buckets        *storage.BucketManager
	http           *http.Client
}

func New(bucket, prefix, origin, accessKey, secretKey string) Store {
	uplog.DisableUplog()
	cred := auth.New(accessKey, secretKey)
	cfg := &storage.Config{UseHTTPS: true}
	httpClient := &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	sdkClient := &client.Client{Client: httpClient}
	return Store{prefix + "/", &sdk{
		bucket: bucket, origin: origin, cred: cred,
		upload: storage.NewFormUploaderEx(cfg, sdkClient), buckets: storage.NewBucketManagerEx(cred, cfg, sdkClient),
		http: httpClient,
	}}
}

func (s *sdk) read(ctx context.Context, key string) (io.ReadCloser, error) {
	address := storage.MakePrivateURLv2(s.cred, s.origin, key, time.Now().Add(10*time.Minute).Unix())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, domain.E(domain.InvalidConfig, "invalid Kodo download request")
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, safeError(ctx, err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, statusError(resp.StatusCode)
	}
	return resp.Body, nil
}

func (s *sdk) insert(ctx context.Context, key string, r io.Reader, n int64) error {
	policy := storage.PutPolicy{Scope: s.bucket + ":" + key, InsertOnly: 1, FsizeLimit: n}
	var ret storage.PutRet
	if err := s.upload.Put(ctx, &ret, policy.UploadToken(s.cred), key, r, n, nil); err != nil {
		return safeError(ctx, err)
	}
	if ret.Key != key {
		return domain.E(domain.Internal, "unexpected Kodo upload response")
	}
	return nil
}

func (s *sdk) list(ctx context.Context, prefix, cursor string, limit int) ([]string, string, error) {
	page, _, err := s.buckets.ListFilesWithContext(ctx, s.bucket, storage.ListInputOptionsPrefix(prefix), storage.ListInputOptionsMarker(cursor), storage.ListInputOptionsLimit(limit))
	if err != nil {
		return nil, "", safeError(ctx, err)
	}
	keys := make([]string, 0, len(page.Items))
	for _, item := range page.Items {
		keys = append(keys, item.Key)
	}
	return keys, page.Marker, nil
}

func safeError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var apiErr *client.ErrorInfo
	if errors.As(err, &apiErr) {
		return statusError(apiErr.Code)
	}
	return domain.E(domain.Internal, "Kodo request failed")
}

func statusError(status int) error {
	switch status {
	case 401, 403:
		return domain.E(domain.AuthFailed, "Kodo authentication or permissions failed")
	case 404, 612:
		return domain.E(domain.NotFound, "Kodo object not found")
	case 409, 614:
		return domain.E(domain.Conflict, "Kodo object already exists")
	case 413, 619:
		return domain.E(domain.DiskLimit, "Kodo upload size limit exceeded")
	default:
		return domain.E(domain.Internal, "Kodo request failed")
	}
}
